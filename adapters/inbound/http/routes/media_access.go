package routes

import (
	"context"
	"core/application/ports"
	"core/application/usecases"
	"errors"
	"io/fs"
	"net/http"
	pathpkg "path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
)

var mediaVariantSuffix = regexp.MustCompile(`_(?:(?:square|landscape|portrait)_(?:icon|thumb|sm|md|lg)|(?:poster|low|medium|high|preview))$`)

// Exclude uploads at the filesystem boundary: the static middleware decodes
// and normalizes paths differently from the router, so a route prefix alone
// cannot protect uploads from encoded or alternate URLs.
type publicStaticFS struct{ fs.FS }

func (s publicStaticFS) Open(name string) (fs.File, error) {
	root, _, _ := strings.Cut(name, "/")
	if strings.EqualFold(root, "uploads") {
		return nil, fs.ErrNotExist
	}
	return s.FS.Open(name)
}

// RemoteMediaReader supplies remote objects after the route authorizes access.
type RemoteMediaReader interface {
	IsRemote(storagePath string) bool
	Open(ctx context.Context, method, storagePath string, headers http.Header) (*http.Response, error)
}

func handleMediaFile(service *usecases.MediaAccessService, tokenDecoder ports.UserTokenDecoder, reader RemoteMediaReader) fiber.Handler {
	return func(c fiber.Ctx) error {
		requestedPath, originalPrefix, ok := mediaStoragePath(c.Path())
		if !ok || service == nil {
			return c.SendStatus(fiber.StatusNotFound)
		}

		decision, err := service.Authorize(c.Context(), originalPrefix, mediaViewerPublicID(c, tokenDecoder), requestedPath)
		if errors.Is(err, ports.ErrNotFound) {
			return c.SendStatus(fiber.StatusNotFound)
		}
		if err != nil {
			return c.SendStatus(fiber.StatusInternalServerError)
		}
		if !decision.Allowed {
			return c.SendStatus(fiber.StatusNotFound)
		}

		if decision.Public && !decision.NoStore {
			c.Set(fiber.HeaderCacheControl, "public, max-age=86400")
		} else {
			c.Set(fiber.HeaderCacheControl, "private, no-store")
		}
		if reader != nil && reader.IsRemote(requestedPath) {
			return sendS3Media(c, reader, requestedPath)
		}
		return c.SendFile(requestedPath)
	}
}

func mediaViewerPublicID(c fiber.Ctx, decoder ports.UserTokenDecoder) *int64 {
	if decoder == nil {
		return nil
	}
	authHeader := c.Get(fiber.HeaderAuthorization)
	parts := strings.SplitN(authHeader, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "bearer") || strings.TrimSpace(parts[1]) == "" {
		return nil
	}
	publicID, err := decoder.DecodeUserPublicID(c.Context(), strings.TrimSpace(parts[1]))
	if err != nil {
		return nil
	}
	return &publicID
}

func mediaStoragePath(requestPath string) (requestedPath, originalPrefix string, ok bool) {
	cleanURL := pathpkg.Clean("/" + strings.TrimSpace(requestPath))
	const uploadPrefix = "/static/uploads/"
	if !strings.HasPrefix(cleanURL, uploadPrefix) {
		return "", "", false
	}

	relative := strings.TrimPrefix(cleanURL, uploadPrefix)
	if relative == "" || relative == "." || strings.HasPrefix(relative, "../") {
		return "", "", false
	}
	requestedPath = filepath.Clean(filepath.FromSlash("." + uploadPrefix + relative))

	extension := filepath.Ext(requestedPath)
	stem := strings.TrimSuffix(filepath.Base(requestedPath), extension)
	stem = mediaVariantSuffix.ReplaceAllString(stem, "")
	if !validMediaStorageStem(stem) {
		return "", "", false
	}
	originalPrefix = filepath.ToSlash(filepath.Join(filepath.Dir(requestedPath), stem))
	if !strings.HasPrefix(originalPrefix, "static/uploads/") {
		return "", "", false
	}
	originalPrefix = "./" + originalPrefix
	return requestedPath, originalPrefix, true
}

// validMediaStorageStem accepts both the legacy UUID filename and the current
// <unix timestamp>_<uuid> filename emitted by MediaRepository.AddMedia. Keep
// this strict: the stem is later used to locate protected media metadata.
func validMediaStorageStem(stem string) bool {
	if _, err := uuid.Parse(stem); err == nil {
		return true
	}

	timestamp, id, found := strings.Cut(stem, "_")
	if !found || timestamp == "" || id == "" || strings.Contains(id, "_") {
		return false
	}
	unixTime, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil || unixTime <= 0 {
		return false
	}
	_, err = uuid.Parse(id)
	return err == nil
}

// The same authorization checks protect both local and S3-backed media.
func sendS3Media(c fiber.Ctx, reader RemoteMediaReader, storagePath string) error {
	method := http.MethodGet
	if c.Method() == fiber.MethodHead {
		method = http.MethodHead
	}
	headers := make(http.Header)
	for _, name := range []string{"Range", "If-Match", "If-None-Match", "If-Modified-Since", "If-Unmodified-Since"} {
		if value := c.Get(name); value != "" {
			headers.Set(name, value)
		}
	}
	// S3 lacks If-Range support. Returning the whole object for conditional range
	// requests is valid and avoids combining bytes from different object versions.
	if c.Get("If-Range") != "" {
		headers.Del("Range")
	}
	response, err := reader.Open(c.Context(), method, storagePath, headers)
	if err != nil {
		return c.SendStatus(fiber.StatusBadGateway)
	}
	switch response.StatusCode {
	case http.StatusOK, http.StatusPartialContent, http.StatusNotModified, http.StatusRequestedRangeNotSatisfiable, http.StatusPreconditionFailed:
		for _, name := range []string{"Content-Type", "Accept-Ranges", "Content-Range", "ETag", "Last-Modified"} {
			if value := response.Header.Get(name); value != "" {
				c.Set(name, value)
			}
		}
		c.Status(response.StatusCode)
		if method == http.MethodHead || response.StatusCode == http.StatusNotModified || response.StatusCode >= 400 {
			defer func() { _ = response.Body.Close() }()
			if method == http.MethodHead && response.ContentLength >= 0 {
				c.Set("Content-Length", strconv.FormatInt(response.ContentLength, 10))
			}
			return nil
		}
		return c.SendStream(response.Body, int(response.ContentLength))
	default:
		_ = response.Body.Close()
		if response.StatusCode == http.StatusNotFound {
			return c.SendStatus(fiber.StatusNotFound)
		}
		return c.SendStatus(fiber.StatusBadGateway)
	}
}
