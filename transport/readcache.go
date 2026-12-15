package main

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/sync/singleflight"
	"google.golang.org/api/drive/v3"
)

const (
	maxPackSize  = 32 << 20
	maxCacheSize = 96 << 20
)

type packEntry struct {
	id   string
	data []byte
}

// The cache stores encrypted packs only for the lifetime of one Restic command.
type packCache struct {
	mu      sync.Mutex
	bytes   int
	recency list.List
	items   map[string]*list.Element
	reads   singleflight.Group
}

func (c *packCache) find(id string) []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := c.items[id]; e != nil {
		c.recency.MoveToFront(e)
		return e.Value.(packEntry).data
	}
	return nil
}

func (c *packCache) put(id string, data []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.items == nil {
		c.items = make(map[string]*list.Element)
	}
	for c.bytes+len(data) > maxCacheSize {
		e := c.recency.Back()
		entry := e.Value.(packEntry)
		delete(c.items, entry.id)
		c.bytes -= len(entry.data)
		c.recency.Remove(e)
	}
	c.items[id] = c.recency.PushFront(packEntry{id, data})
	c.bytes += len(data)
}

func readRange(value string, size int64) (int64, int64, bool) {
	value, ok := strings.CutPrefix(value, "bytes=")
	if !ok {
		return 0, 0, false
	}
	a, z, ok := strings.Cut(value, "-")
	if !ok || a == "" {
		return 0, 0, false
	}
	start, err := strconv.ParseInt(a, 10, 64)
	if err != nil || start < 0 || start >= size {
		return 0, 0, false
	}
	end := size - 1
	if z != "" {
		end, err = strconv.ParseInt(z, 10, 64)
		if err != nil || end < start || end >= size {
			return 0, 0, false
		}
	}
	return start, end, true
}

func (b *backing) loadPack(ctx context.Context, f *drive.File) ([]byte, error) {
	value, err, _ := b.packs.reads.Do(f.Id, func() (any, error) {
		if cached := b.packs.find(f.Id); cached != nil {
			return cached, nil
		}
		res, err := b.openMedia(ctx, f.Id, "")
		if err != nil {
			return nil, err
		}
		defer res.Body.Close()
		data, err := io.ReadAll(io.LimitReader(res.Body, f.Size+1))
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(data)
		if int64(len(data)) != f.Size || hex.EncodeToString(sum[:]) != f.Name {
			return nil, errConflict
		}
		b.packs.put(f.Id, data)
		return data, nil
	})
	if err != nil {
		return nil, err
	}
	return value.([]byte), nil
}

func (b *backing) downloadPack(w http.ResponseWriter, r *http.Request, f *drive.File) bool {
	rangeHeader := r.Header.Get("Range")
	if f.Size <= 0 || f.Size > maxPackSize || rangeHeader == "" || rangeHeader == "bytes=0-" {
		return false
	}
	start, end, ok := readRange(rangeHeader, f.Size)
	if !ok {
		return false
	}
	data, err := b.loadPack(r.Context(), f)
	if err != nil {
		responseError(w, err)
		return true
	}
	w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, f.Size))
	w.Header().Set("Content-Length", strconv.FormatInt(end-start+1, 10))
	w.Header().Set("Content-Type", "application/octet-stream")
	w.WriteHeader(http.StatusPartialContent)
	_, _ = w.Write(data[start : end+1])
	return true
}
