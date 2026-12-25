package storekit

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

type contextBlobReader struct {
	ctx context.Context
	r   io.Reader
}

func (r contextBlobReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

func verifyBlobStreaming(ctx context.Context, s *Store, d string, buf []byte) error {
	path, err := s.blobPath(d)
	if err != nil {
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err = io.CopyBuffer(h, contextBlobReader{ctx, f}, buf); err != nil {
		return err
	}
	if actual := sha256Address(h.Sum(nil)); actual != d {
		return fmt.Errorf("blob %s does not match its content address (got %s)", d, actual)
	}
	return nil
}

// PublishIndex publishes a staged OCI image index and its referenced content
// to the same StoreKit image inventory as Add. The returned digest identifies
// those exact bytes; a failed publication does not move ref.
func (s *ImageStore) PublishIndex(ctx context.Context, digest, ref string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if strings.TrimSpace(ref) == "" || strings.ContainsAny(ref, "\r\n") {
		return "", fmt.Errorf("publish image index: invalid reference %q", ref)
	}
	return s.store.finalizeImage(ctx, Entry{
		Key: digest, Payload: digest, MediaType: MediaTypeOCIIndex,
		Annotations: map[string]string{AnnotationImageName: ref, AnnotationImageReferences: ref, AnnotationCreated: time.Now().UTC().Format(time.RFC3339)},
	})
}

// finalizeImage checks everything an image consists of and gives its key to it. The references of an entry that has
// the same content already are kept.
func (s *Store) finalizeImage(ctx context.Context, e Entry) (string, error) {
	if err := e.check(); err != nil {
		return "", err
	}
	err := s.changeIndex(ctx, func(idx *storeIndex) error {
		if err := s.checkImage(ctx, e); err != nil {
			return err
		}
		if at := idx.find(e.Key); at >= 0 {
			e = mergeImageReferences(idx.Manifests[at].imageEntry(), e)
		}
		_, err := s.put(idx, e)
		return err
	})
	if err != nil {
		return "", err
	}
	return e.Payload, nil
}

func (s *Store) checkImage(ctx context.Context, e Entry) error {
	var idx storeIndex
	if err := s.readJSON(e.Payload, &idx); err != nil {
		return fmt.Errorf("read image index %s: %w", e.Payload, err)
	}
	if idx.SchemaVersion != 2 || len(idx.Manifests) == 0 || (idx.MediaType != "" && idx.MediaType != e.MediaType) {
		return fmt.Errorf("image index %s does not describe a nonempty %s image index", e.Payload, e.MediaType)
	}
	buf := make([]byte, 32<<10)
	if err := s.walkImageGraph(e.Payload, e.MediaType, func(d string) error {
		return verifyBlobStreaming(ctx, s, d, buf)
	}); err != nil {
		return err
	}
	return ctx.Err()
}
