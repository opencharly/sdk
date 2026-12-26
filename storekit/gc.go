package storekit

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
)

// What an entry had under its key before, and what a deleted entry had, stays in the store as blobs that no entry
// reaches. The functions here find these and remove what the caller picks, so a command can report first and
// delete after.

// UnreferencedBlob is one blob no entry reaches, with the bytes it occupies.
//
// Size is the file's own length, which is what removing it frees: a blob is content-addressed and
// linked — never copied — into views, so its own bytes are the only bytes attributable to it here.
// A caller that reports a total should say "up to", for the same reason `/charly-core:clean` says
// it of `--deep`: a link means the freed space can be less than the sum.
type UnreferencedBlob struct {
	// Digest is the blob's content address, as Blobs() reports it (`<alg>:<hex>`).
	Digest string
	// Size is the blob file's length in bytes.
	Size int64
}

// ReachableBlobs returns the digest of every blob an entry needs: its manifest, and what that names.
func (s *Store) ReachableBlobs() (map[string]bool, error) {
	idx, err := s.readIndex()
	if err != nil {
		return nil, err
	}
	live := make(map[string]bool, len(idx.Manifests))
	for _, d := range idx.Manifests {
		if err := s.walkImageGraph(d.Digest, d.MediaType, func(dgst string) error {
			live[dgst] = true
			return nil
		}); err != nil {
			return nil, fmt.Errorf("what the entry %q holds: %w", d.key(), err)
		}
	}
	return live, nil
}

// UnreferencedBlobs lists the store's blobs that no entry reaches, with sizes, sorted by digest.
//
// READ-ONLY. It removes nothing — see the header. The caller decides what to do with the list,
// and RemoveBlob is how it does it.
func (s *Store) UnreferencedBlobs() ([]UnreferencedBlob, error) {
	live, err := s.ReachableBlobs()
	if err != nil {
		return nil, err
	}
	blobs, err := s.Blobs()
	if err != nil {
		return nil, err
	}
	var out []UnreferencedBlob
	for _, dgst := range blobs {
		if live[dgst] {
			continue
		}
		p, err := s.blobPath(dgst)
		if err != nil {
			return nil, err
		}
		fi, err := os.Stat(p)
		if err != nil {
			if os.IsNotExist(err) {
				// Listed then gone: a concurrent removal won the race. Not an error, and not a
				// candidate either — reporting it would hand the caller a digest to remove that
				// no longer exists, and its removal would then be the very race this skip avoids.
				continue
			}
			return nil, fmt.Errorf("size blob %s: %w", dgst, err)
		}
		out = append(out, UnreferencedBlob{Digest: dgst, Size: fi.Size()})
	}
	return out, nil
}

// ErrInUse is the error of a blob that an entry has.
var ErrInUse = errors.New("an entry still reaches it")

// RemoveBlob deletes ONE blob by digest. It is the caller's destructive half, never implicit.
//
// It REFUSES, with ErrInUse, a digest an entry still reaches: a sweep that has not re-read the store since it
// listed candidates must not be able to free live bytes on a second call. That check is one
// Entries() walk, and it is the difference between a GC and a delete primitive.
func (s *Store) RemoveBlob(dgst string) error {
	written, err := s.sweeping()
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("another process stores content: %w", err)
	}
	defer func() { _ = written() }()
	release, err := s.lockLayout(context.Background())
	if err != nil {
		return err
	}
	defer func() { _ = release() }()
	live, err := s.ReachableBlobs()
	if err != nil {
		return err
	}
	if live[dgst] {
		return fmt.Errorf("refusing to remove %s: %w", dgst, ErrInUse)
	}
	p, err := s.blobPath(dgst)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove blob %s: %w", dgst, err)
	}
	return nil
}

// DeleteEntry takes an entry out of the index and says whether there was one. Its files stay, because another
// entry may have them too: UnreferencedBlobs finds those that none has.
func (s *Store) DeleteEntry(key string) (removed bool, err error) {
	if key == "" {
		return false, errors.New("a store entry has a key")
	}
	idx, err := s.readIndex()
	if err != nil {
		return false, err
	}
	if _, ok := idx.at[key]; !ok {
		return false, nil
	}
	err = s.changeIndex(context.Background(), func(idx *storeIndex) error {
		if at := idx.find(key); at >= 0 {
			idx.Manifests, removed = slices.Delete(idx.Manifests, at, at+1), true
		}
		return nil
	})
	return removed, err
}

// BlobBytes sums the sizes of a candidate list, for a report line.
func BlobBytes(blobs []UnreferencedBlob) int64 {
	var n int64
	for _, b := range blobs {
		n += b.Size
	}
	return n
}
