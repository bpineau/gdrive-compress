package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"google.golang.org/api/drive/v3"
	"google.golang.org/api/googleapi"
)

type imgFile struct {
	ID           string
	Name         string
	Size         int64
	ModifiedTime string
	Version      int64
	MD5          string
}

var errLimitReached = errors.New("limit reached")

func listImages(ctx context.Context, srv *drive.Service, minSize int64, processed map[string]logEntry, limit, maxSize int) ([]imgFile, error) {
	var out []imgFile
	err := srv.Files.List().
		Q("'me' in owners and mimeType='image/jpeg' and trashed=false").
		Fields("nextPageToken, files(id, name, size, modifiedTime, version, md5Checksum)").
		PageSize(1000).
		Spaces("drive").
		Pages(ctx, func(res *drive.FileList) error {
			for _, f := range res.Files {
				if e, ok := processed[f.Id]; f.Size <= minSize || ok && e.matches(f.Md5Checksum, f.Size, maxSize) {
					continue
				}
				out = append(out, imgFile{
					ID:           f.Id,
					Name:         f.Name,
					Size:         f.Size,
					ModifiedTime: f.ModifiedTime, Version: f.Version, MD5: f.Md5Checksum,
				})
				if limit > 0 && len(out) >= limit {
					return errLimitReached
				}
			}
			return nil
		})
	if err != nil && !errors.Is(err, errLimitReached) {
		return nil, fmt.Errorf("files.list: %w", err)
	}
	return out, nil
}

func download(ctx context.Context, srv *drive.Service, fileID string) ([]byte, error) {
	var data []byte
	err := withRetry(ctx, func() error {
		res, err := srv.Files.Get(fileID).Context(ctx).Download()
		if err != nil {
			return err
		}
		defer func() { _ = res.Body.Close() }()
		data, err = io.ReadAll(res.Body)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("download: %w", err)
	}
	return data, nil
}

// replaceContent updates the file content in place, preserving the original
// modifiedTime so Drive's "Recent" / sort-by-date isn't disturbed.
func replaceContent(ctx context.Context, srv *drive.Service, f imgFile, content []byte) error {
	if f.Version == 0 || f.MD5 == "" || f.ModifiedTime == "" {
		return fmt.Errorf("incomplete file metadata")
	}
	return withRetry(ctx, func() error {
		current, err := srv.Files.Get(f.ID).Fields("ownedByMe,trashed,mimeType,version,md5Checksum,modifiedTime").Context(ctx).Do()
		if err != nil {
			return err
		}
		if !current.OwnedByMe || current.Trashed || current.MimeType != "image/jpeg" ||
			current.Version != f.Version || current.Md5Checksum != f.MD5 || current.ModifiedTime != f.ModifiedTime {
			return fmt.Errorf("file changed since listing; run again")
		}
		update := srv.Files.Update(f.ID, &drive.File{MimeType: "image/jpeg", ModifiedTime: f.ModifiedTime}).
			Media(bytes.NewReader(content), googleapi.ContentType("image/jpeg"), googleapi.ChunkSize(0)).
			Context(ctx)
		if etag := current.Header.Get("ETag"); etag != "" {
			update.Header().Set("If-Match", etag)
		}
		_, err = update.Do()
		return err
	})
}

// withRetry runs op, retrying transient 429/5xx/network failures with
// exponential backoff, up to 5 attempts.
func withRetry(ctx context.Context, op func() error) error {
	var lastErr error
	for attempt := range 5 {
		err := op()
		if err == nil {
			return nil
		}
		lastErr = err
		if !shouldRetry(err) {
			return err
		}
		if attempt == 4 {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(1<<attempt) * time.Second):
		}
	}
	return fmt.Errorf("after retries: %w", lastErr)
}

func shouldRetry(err error) bool {
	if ge, ok := errors.AsType[*googleapi.Error](err); ok {
		return ge.Code == 429 || ge.Code >= 500
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "timeout") || strings.Contains(msg, "connection reset") || strings.Contains(msg, "eof")
}
