package storage

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestS3ObjectRoundTrip(t *testing.T) {
	endpoint := os.Getenv("S3_TEST_ENDPOINT")
	if endpoint == "" {
		t.Skip("set S3_TEST_ENDPOINT to run against MinIO or S3")
	}
	t.Setenv("S3_ENDPOINT", endpoint)
	t.Setenv("S3_BUCKET", os.Getenv("S3_TEST_BUCKET"))
	t.Setenv("S3_ACCESS_KEY", os.Getenv("S3_TEST_ACCESS_KEY"))
	t.Setenv("S3_SECRET_KEY", os.Getenv("S3_TEST_SECRET_KEY"))
	t.Setenv("S3_REGION", "us-east-1")
	client, err := FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	for _, size := range []int64{128, 65 << 20} {
		local := filepath.Join(t.TempDir(), "sample.bin")
		file, err := os.Create(local)
		if err != nil {
			t.Fatal(err)
		}
		if err := file.Truncate(size); err != nil {
			t.Fatal(err)
		}
		if _, err := file.WriteAt([]byte("hello"), 0); err != nil {
			t.Fatal(err)
		}
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
		remote := Prefix + "test/" + filepath.Base(filepath.Dir(local)) + "/sample +.bin"
		t.Cleanup(func() {
			if err := client.Delete(context.Background(), remote); err != nil {
				t.Error(err)
			}
		})
		if err := client.UploadFile(ctx, remote, local); err != nil {
			t.Fatal(err)
		}
		var downloaded bytes.Buffer
		response, err := client.Open(ctx, http.MethodGet, remote, http.Header{"Range": {"bytes=0-4"}})
		if err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != http.StatusPartialContent {
			_ = response.Body.Close()
			t.Fatalf("unexpected range status %d", response.StatusCode)
		}
		_, copyErr := io.Copy(&downloaded, response.Body)
		if err := errors.Join(copyErr, response.Body.Close()); err != nil {
			t.Fatal(err)
		}
		if downloaded.String() != "hello" {
			t.Fatal("range content mismatch")
		}
		response, err = client.Open(ctx, http.MethodHead, remote, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := response.Body.Close(); err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != http.StatusOK || response.ContentLength != size {
			t.Fatalf("unexpected HEAD response: %d, size %d", response.StatusCode, response.ContentLength)
		}
		if err := client.Delete(ctx, remote); err != nil {
			t.Fatal(err)
		}
		response, err = client.Open(ctx, http.MethodGet, remote, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := response.Body.Close(); err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != http.StatusNotFound {
			t.Fatalf("unexpected deleted-object status %d", response.StatusCode)
		}
	}
}
