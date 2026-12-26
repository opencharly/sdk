package storekit

import (
	"context"
	"fmt"
	"io"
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

func verifyBlobStreaming(ctx context.Context, s *Store, d string) error {
	f, err := s.openBlob(d)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	actual, err := digestOfStream(contextBlobReader{ctx, f})
	if err != nil {
		return err
	}
	if actual != d {
		return fmt.Errorf("blob %s does not match its content address (got %s)", d, actual)
	}
	return nil
}

// PublishIndex publishes a staged OCI image index and its referenced content
// to the same StoreKit image inventory as Add. Who stages the content calls Writing before. The returned digest identifies
// those exact bytes; a failed publication does not move ref.
func (s *ImageStore) PublishIndex(ctx context.Context, digest, ref string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if strings.TrimSpace(ref) == "" || strings.ContainsAny(ref, "\r\n") {
		return "", fmt.Errorf("publish image index: invalid reference %q", ref)
	}
	if err := s.finalizeImage(ctx, digest, MediaTypeOCIIndex, ref); err != nil {
		return "", err
	}
	return digest, nil
}

// finalizeImage checks everything an image consists of, makes it an entry, and gives the reference to it. Both are
// in the index at once. The check reads the whole image, so it comes before the lock of the index, which every writer
// needs: Writing keeps a sweep from what is checked.
func (s *ImageStore) finalizeImage(ctx context.Context, digest, mediaType, ref string) error {
	image := Entry{Key: digest, MediaType: mediaType, Payload: digest}
	release, err := s.store.Writing()
	if err != nil {
		return err
	}
	defer func() { _ = release() }()
	if err := s.store.checkImage(ctx, image); err != nil {
		return err
	}
	named, err := s.store.PutBlob([]byte(digest))
	if err != nil {
		return err
	}
	return s.store.changeIndex(ctx, func(idx *storeIndex) error {
		for _, e := range []Entry{image, {
			Key: referenceKey(ref), MediaType: mediaTypeReference, Payload: named,
			Annotations: map[string]string{AnnotationImageName: ref, AnnotationCreated: time.Now().UTC().Format(time.RFC3339)},
		}} {
			if _, err := s.store.put(idx, e); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) checkImage(ctx context.Context, e Entry) error {
	var idx storeIndex
	if err := s.readJSON(e.Payload, &idx); err != nil {
		return fmt.Errorf("read image index %s: %w", e.Payload, err)
	}
	if idx.SchemaVersion != 2 || len(idx.Manifests) == 0 || (idx.MediaType != "" && idx.MediaType != e.MediaType) {
		return fmt.Errorf("image index %s does not describe a nonempty %s image index", e.Payload, e.MediaType)
	}
	if err := s.walkImageGraph(e.Payload, e.MediaType, func(d string) error {
		return verifyBlobStreaming(ctx, s, d)
	}); err != nil {
		return err
	}
	return ctx.Err()
}
