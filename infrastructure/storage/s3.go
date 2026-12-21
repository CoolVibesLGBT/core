package storage

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// S3-backed records have their own namespace under the existing media route.
// Keeping this marker in the stored path allows old local records to coexist.
const Prefix = "./static/uploads/s3/"

func Enabled() bool { return strings.TrimSpace(os.Getenv("S3_ENDPOINT")) != "" }

func IsRemote(storagePath string) bool {
	return strings.HasPrefix(filepath.ToSlash(filepath.Clean(storagePath)), strings.TrimPrefix(Prefix, "./"))
}

func objectKey(storagePath string) (string, error) {
	clean := filepath.ToSlash(filepath.Clean(storagePath))
	if !IsRemote(storagePath) || clean != strings.TrimPrefix(filepath.ToSlash(storagePath), "./") {
		return "", errors.New("invalid S3 storage path")
	}
	return strings.TrimPrefix(clean, strings.TrimPrefix(Prefix, "./")), nil
}

type Client struct {
	endpoint                             *url.URL
	bucket, region, accessKey, secretKey string
}

var httpClient = &http.Client{
	Timeout:       15 * time.Minute,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func FromEnv() (*Client, error) {
	endpoint, err := url.Parse(strings.TrimSpace(os.Getenv("S3_ENDPOINT")))
	bucket := strings.TrimSpace(os.Getenv("S3_BUCKET"))
	accessKey := strings.TrimSpace(os.Getenv("S3_ACCESS_KEY"))
	secretKey := os.Getenv("S3_SECRET_KEY")
	region := strings.TrimSpace(os.Getenv("S3_REGION"))
	if region == "" {
		region = "us-east-1"
	}
	if err != nil || endpoint == nil || (endpoint.Scheme != "http" && endpoint.Scheme != "https") || endpoint.Host == "" || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.Fragment != "" || strings.Trim(endpoint.Path, "/") != "" {
		return nil, errors.New("S3_ENDPOINT must be an HTTP or HTTPS origin")
	}
	if bucket == "" || strings.ContainsAny(bucket, "/\\") || accessKey == "" || secretKey == "" {
		return nil, errors.New("S3_BUCKET, S3_ACCESS_KEY and S3_SECRET_KEY are required")
	}
	return &Client{endpoint: endpoint, bucket: bucket, region: region, accessKey: accessKey, secretKey: secretKey}, nil
}

func ValidateConfiguration() error {
	if !Enabled() && os.Getenv("S3_BUCKET") == "" && os.Getenv("S3_ACCESS_KEY") == "" && os.Getenv("S3_SECRET_KEY") == "" {
		return nil
	}
	_, err := FromEnv()
	return err
}

func digest(data []byte) string {
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}

func mac(key []byte, value string) []byte {
	hash := hmac.New(sha256.New, key)
	hash.Write([]byte(value))
	return hash.Sum(nil)
}

func awsEscape(s string) string { return strings.ReplaceAll(url.QueryEscape(s), "+", "%20") }

// request signs path-style S3 requests using AWS Signature Version 4.
func (c *Client) request(ctx context.Context, method, key string, query url.Values, body io.Reader, length int64, payloadHash string, headers http.Header) (*http.Response, error) {
	u := *c.endpoint
	u.Path = "/" + c.bucket + "/" + key
	segments := strings.Split(u.Path, "/")
	for i, segment := range segments {
		segments[i] = awsEscape(segment)
	}
	u.RawPath = strings.Join(segments, "/")
	u.RawQuery = strings.ReplaceAll(query.Encode(), "+", "%20")
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return nil, err
	}
	for name, values := range headers {
		req.Header[name] = values
	}
	req.ContentLength = length
	if length == 0 && body != nil {
		req.Body = http.NoBody
	}
	now := time.Now().UTC()
	date := now.Format("20060102")
	timestamp := now.Format("20060102T150405Z")
	req.Header.Set("X-Amz-Date", timestamp)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)
	signedHeaders := "host;x-amz-content-sha256;x-amz-date"
	canonicalHeaders := "host:" + u.Host + "\nx-amz-content-sha256:" + payloadHash + "\nx-amz-date:" + timestamp + "\n"
	canonical := strings.Join([]string{method, u.EscapedPath(), u.RawQuery, canonicalHeaders, signedHeaders, payloadHash}, "\n")
	scope := date + "/" + c.region + "/s3/aws4_request"
	stringToSign := "AWS4-HMAC-SHA256\n" + timestamp + "\n" + scope + "\n" + digest([]byte(canonical))
	keyDate := mac([]byte("AWS4"+c.secretKey), date)
	signingKey := mac(mac(mac(keyDate, c.region), "s3"), "aws4_request")
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+c.accessKey+"/"+scope+", SignedHeaders="+signedHeaders+", Signature="+hex.EncodeToString(mac(signingKey, stringToSign)))
	return httpClient.Do(req)
}

func responseError(resp *http.Response) error {
	defer func() { _ = resp.Body.Close() }()
	var result struct {
		Code string `xml:"Code"`
	}
	_ = xml.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&result)
	return fmt.Errorf("S3 request failed: HTTP %d (%s)", resp.StatusCode, result.Code)
}

func (c *Client) Open(ctx context.Context, method, storagePath string, headers http.Header) (*http.Response, error) {
	key, err := objectKey(storagePath)
	if err != nil {
		return nil, err
	}
	return c.request(ctx, method, key, nil, nil, 0, digest(nil), headers)
}

func (c *Client) Download(ctx context.Context, storagePath string, dst io.Writer) error {
	resp, err := c.Open(ctx, http.MethodGet, storagePath, nil)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return responseError(resp)
	}
	_, copyErr := io.Copy(dst, resp.Body)
	return errors.Join(copyErr, resp.Body.Close())
}

func (c *Client) Delete(ctx context.Context, storagePath string) error {
	resp, err := c.Open(ctx, http.MethodDelete, storagePath, nil)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusNotFound {
		return responseError(resp)
	}
	return resp.Body.Close()
}

func (c *Client) UploadFile(ctx context.Context, storagePath, localPath string) error {
	key, err := objectKey(storagePath)
	if err != nil {
		return err
	}
	file, err := os.Open(localPath)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	contentType := mime.TypeByExtension(path.Ext(key))
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	headers := http.Header{"Content-Type": {contentType}}
	const partSize = int64(64 << 20)
	if info.Size() <= partSize {
		resp, err := c.putSection(ctx, key, nil, file, 0, info.Size(), headers)
		if err != nil {
			return err
		}
		return resp.Body.Close()
	}
	return c.multipartUpload(ctx, key, file, info.Size(), max(partSize, (info.Size()+9999)/10000), headers)
}

func (c *Client) putSection(ctx context.Context, key string, query url.Values, file *os.File, offset, size int64, headers http.Header) (*http.Response, error) {
	section := io.NewSectionReader(file, offset, size)
	hash := sha256.New()
	if _, err := io.Copy(hash, section); err != nil {
		return nil, err
	}
	if _, err := section.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	resp, err := c.request(ctx, http.MethodPut, key, query, section, size, hex.EncodeToString(hash.Sum(nil)), headers)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, responseError(resp)
	}
	return resp, nil
}

func (c *Client) multipartUpload(ctx context.Context, key string, file *os.File, size, partSize int64, headers http.Header) (retErr error) {
	resp, err := c.request(ctx, http.MethodPost, key, url.Values{"uploads": {""}}, nil, 0, digest(nil), headers)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return responseError(resp)
	}
	var initiation struct {
		UploadID string `xml:"UploadId"`
	}
	err = xml.NewDecoder(resp.Body).Decode(&initiation)
	_ = resp.Body.Close()
	if err != nil {
		return err
	}
	if initiation.UploadID == "" {
		return errors.New("S3 returned an empty multipart upload ID")
	}
	query := url.Values{"uploadId": {initiation.UploadID}}
	defer func() {
		if retErr != nil {
			abortCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if reply, err := c.request(abortCtx, http.MethodDelete, key, query, nil, 0, digest(nil), nil); err == nil {
				_ = reply.Body.Close()
			}
		}
	}()
	type part struct {
		Number int    `xml:"PartNumber"`
		ETag   string `xml:"ETag"`
	}
	completion := struct {
		XMLName xml.Name `xml:"CompleteMultipartUpload"`
		Parts   []part   `xml:"Part"`
	}{}
	for offset, number := int64(0), 1; offset < size; offset, number = offset+partSize, number+1 {
		partQuery := url.Values{"uploadId": {initiation.UploadID}, "partNumber": {strconv.Itoa(number)}}
		resp, err := c.putSection(ctx, key, partQuery, file, offset, min(partSize, size-offset), nil)
		if err != nil {
			return err
		}
		etag := resp.Header.Get("ETag")
		_ = resp.Body.Close()
		if etag == "" {
			return errors.New("S3 returned an empty part ETag")
		}
		completion.Parts = append(completion.Parts, part{Number: number, ETag: etag})
	}
	payload, err := xml.Marshal(completion)
	if err != nil {
		return err
	}
	resp, err = c.request(ctx, http.MethodPost, key, query, strings.NewReader(string(payload)), int64(len(payload)), digest(payload), http.Header{"Content-Type": {"application/xml"}})
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return responseError(resp)
	}
	defer func() { _ = resp.Body.Close() }()
	var result struct {
		XMLName xml.Name
		Code    string `xml:"Code"`
	}
	if err := xml.NewDecoder(resp.Body).Decode(&result); err != nil {
		return err
	}
	if result.XMLName.Local != "CompleteMultipartUploadResult" {
		return fmt.Errorf("S3 multipart completion failed: %s", result.Code)
	}
	return nil
}

// Reader provides the configured S3 object stream to the HTTP adapter.
type Reader struct{}

func (Reader) IsRemote(storagePath string) bool { return IsRemote(storagePath) }

func (Reader) Open(ctx context.Context, method, storagePath string, headers http.Header) (*http.Response, error) {
	client, err := FromEnv()
	if err != nil {
		return nil, err
	}
	return client.Open(ctx, method, storagePath, headers)
}
