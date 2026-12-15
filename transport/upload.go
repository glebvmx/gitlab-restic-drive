package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"google.golang.org/api/drive/v3"
	"google.golang.org/api/googleapi"
)

const chunkSize = 8 << 20

// The intent contains only a Drive file ID. Keep it across Restic retries and
// process exits so an ambiguous POST cannot create a second object.
func (b *backing) intent(ctx context.Context, parent, name string) (string, string, bool, error) {
	key := sha256.Sum256([]byte(b.root + "/" + parent + "/" + name))
	path := filepath.Join(b.pending, hex.EncodeToString(key[:]))
	raw, err := os.ReadFile(path)
	if err == nil {
		if !driveID.Match(raw) {
			return "", "", false, errConflict
		}
		return string(raw), path, true, nil
	}
	if !os.IsNotExist(err) {
		return "", "", false, err
	}
	ids, err := retry(ctx, func() (*drive.GeneratedIds, error) {
		return b.api.Files.GenerateIds().Count(1).Space("drive").Context(ctx).Do()
	})
	if err != nil {
		return "", "", false, err
	}
	if len(ids.Ids) != 1 || !driveID.MatchString(ids.Ids[0]) {
		return "", "", false, errConflict
	}
	tmp, err := os.CreateTemp(b.pending, "new-")
	if err != nil {
		return "", "", false, err
	}
	defer os.Remove(tmp.Name())
	_, err = io.WriteString(tmp, ids.Ids[0])
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return "", "", false, err
	}
	if err = os.Link(tmp.Name(), path); err != nil {
		return "", "", false, err
	}
	dir, err := os.Open(b.pending)
	if err != nil {
		return "", "", false, err
	}
	defer dir.Close()
	if err = dir.Sync(); err != nil {
		return "", "", false, err
	}
	return ids.Ids[0], path, false, nil
}

func uploadMatch(file *drive.File, parent, name string, size int64, sha string) bool {
	return file != nil && !file.Trashed && !file.Shared && file.MimeType != folder &&
		file.Name == name && len(file.Parents) == 1 && file.Parents[0] == parent &&
		file.Size == size && file.Sha256Checksum == sha
}

func forgetIntent(path string) error {
	err := os.Remove(path)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

func (b *backing) save(ctx context.Context, parent, kind, name string, size int64, body io.Reader, existing *drive.File) error {
	if size <= 0 {
		return errConflict
	}
	intentPath := ""
	id := ""
	if existing == nil {
		var err error
		var previous bool
		id, intentPath, previous, err = b.intent(ctx, parent, name)
		if err != nil {
			return err
		}
		if previous {
			prior, err := b.get(ctx, id)
			if err == nil {
				existing = prior
			} else if apiCode(err) != 404 {
				return err
			}
		}
	}
	if existing != nil {
		hash := sha256.New()
		n, err := io.Copy(hash, io.LimitReader(body, size))
		sha := hex.EncodeToString(hash.Sum(nil))
		if err != nil || n != size || kind != "config" && sha != name || !uploadMatch(existing, parent, name, size, sha) {
			return errConflict
		}
		if intentPath != "" {
			return forgetIntent(intentPath)
		}
		// A completed attempt may have left its intent shortly before a process exit.
		key := sha256.Sum256([]byte(b.root + "/" + parent + "/" + name))
		path := filepath.Join(b.pending, hex.EncodeToString(key[:]))
		data, err := os.ReadFile(path)
		if err == nil && string(data) == existing.Id {
			return forgetIntent(path)
		}
		if err == nil || !os.IsNotExist(err) {
			return errConflict
		}
		return nil
	}
	session, err := b.beginUpload(ctx, parent, name, id, size)
	if err != nil {
		return err
	}
	sha, err := b.sendChunks(ctx, session, kind, name, size, body)
	if err != nil {
		return err
	}
	file, err := b.get(ctx, id)
	if err != nil {
		return err
	}
	if !uploadMatch(file, parent, name, size, sha) {
		return errConflict
	}
	return forgetIntent(intentPath)
}

func (b *backing) beginUpload(ctx context.Context, parent, name, id string, size int64) (string, error) {
	meta, err := json.Marshal(&drive.File{Id: id, Name: name, MimeType: "application/octet-stream", Parents: []string{parent}})
	if err != nil {
		return "", err
	}
	return retry(ctx, func() (string, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.uploadURL+"?uploadType=resumable", bytes.NewReader(meta))
		if err != nil {
			return "", err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Upload-Content-Type", "application/octet-stream")
		req.Header.Set("X-Upload-Content-Length", strconv.FormatInt(size, 10))
		response, err := b.http.Do(req)
		if err != nil {
			return "", err
		}
		defer response.Body.Close()
		if err := googleapi.CheckResponse(response); err != nil {
			return "", err
		}
		location := response.Header.Get("Location")
		u, e := url.Parse(location)
		base, _ := url.Parse(b.uploadURL)
		if e != nil || u.Scheme != base.Scheme || u.Host != base.Host ||
			u.User != nil || u.Path != base.Path || u.Query().Get("upload_id") == "" {
			return "", errors.New("invalid resumable upload location")
		}
		return location, nil
	})
}

func (b *backing) put(ctx context.Context, session, contentRange string, contents []byte, size int64) (int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, session, bytes.NewReader(contents))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Content-Range", contentRange)
	response, err := b.http.Do(req)
	if err != nil {
		return 0, err
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case 200, 201:
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 1<<20))
		return size, nil
	case 308:
		value := response.Header.Get("Range")
		if value == "" {
			return 0, nil
		}
		value, ok := strings.CutPrefix(value, "bytes=0-")
		if !ok {
			return 0, errConflict
		}
		n, err := strconv.ParseInt(value, 10, 64)
		if err != nil || n < 0 || n >= size-1 {
			return 0, errConflict
		}
		return n + 1, nil
	default:
		return 0, googleapi.CheckResponse(response)
	}
}

func (b *backing) sendChunks(ctx context.Context, session, kind, name string, size int64, body io.Reader) (string, error) {
	buffer := make([]byte, min(chunkSize, size))
	hash := sha256.New()
	var sha string
	for start := int64(0); start < size; {
		next := min(start+int64(len(buffer)), size)
		chunk := buffer[:next-start]
		if _, err := io.ReadFull(body, chunk); err != nil {
			return "", err
		}
		_, _ = hash.Write(chunk)
		if next == size {
			sha = hex.EncodeToString(hash.Sum(nil))
			if kind != "config" && sha != name {
				return "", errConflict
			}
		}
		ack := start
		for attempt := 0; ack < next; attempt++ {
			if attempt == 5 {
				return "", errors.New("resumable upload stalled")
			}
			r := fmt.Sprintf("bytes %d-%d/%d", ack, next-1, size)
			position, err := b.put(ctx, session, r, chunk[ack-start:], size)
			if err != nil {
				if !transient(err) {
					return "", err
				}
				timer := time.NewTimer(time.Duration(1<<attempt) * 300 * time.Millisecond)
				select {
				case <-ctx.Done():
					timer.Stop()
					return "", ctx.Err()
				case <-timer.C:
				}
				position, err = retry(ctx, func() (int64, error) {
					return b.put(ctx, session, fmt.Sprintf("bytes */%d", size), nil, size)
				})
				if err != nil {
					return "", err
				}
			}
			if position < ack || position > next {
				return "", errConflict
			}
			ack = position
		}
		start = next
	}
	return sha, nil
}
