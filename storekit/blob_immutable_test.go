package storekit

// PutBlob gives a blob its place with link(2) and leaves a right one alone, so a concurrent LinkBlob never fails with
// ENOENT.

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestPutBlob_ConcurrentSameBytesIsCreateOnly(t *testing.T) {
	dir := t.TempDir()
	s := OpenStoreDir(filepath.Join(dir, "store"))
	data := bytes.Repeat([]byte("need-label-store"), 64*1024) // 1 MiB
	dgst, err := DigestOf(data)
	if err != nil {
		t.Fatalf("digest: %v", err)
	}
	blob, err := s.BlobPath(dgst)
	if err != nil {
		t.Fatalf("blob path: %v", err)
	}

	const n = 8
	var putters sync.WaitGroup
	errs := make([]error, n)
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		putters.Add(1)
		go func() {
			defer putters.Done()
			<-start
			_, errs[i] = s.PutBlob(data)
		}()
	}

	var mu sync.Mutex
	var inodes []os.FileInfo

	stopSample := make(chan struct{})
	var sampleWG sync.WaitGroup
	sampleWG.Add(1)
	go func() {
		defer sampleWG.Done()
		for {
			select {
			case <-stopSample:
				return
			default:
			}
			if fi, serr := os.Stat(blob); serr == nil {
				mu.Lock()
				inodes = append(inodes, fi)
				mu.Unlock()
			}
		}
	}()

	var linkErrs []error
	stopLink := make(chan struct{})
	var linkWG sync.WaitGroup
	linkWG.Add(1)
	go func() {
		defer linkWG.Done()
		view := filepath.Join(dir, "views", "v")
		for {
			select {
			case <-stopLink:
				return
			default:
			}
			if merr := os.MkdirAll(filepath.Dir(view), 0o755); merr != nil {
				return
			}
			if lerr := s.LinkBlob(dgst, view); lerr != nil {
				if strings.Contains(lerr.Error(), "is not in the store") {
					time.Sleep(time.Millisecond)
					continue
				}
				mu.Lock()
				linkErrs = append(linkErrs, lerr)
				mu.Unlock()
				return
			}
			_ = os.Remove(view)
		}
	}()

	close(start)
	putters.Wait()
	close(stopSample)
	close(stopLink)
	sampleWG.Wait()
	linkWG.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("put %d: %v", i, err)
		}
	}
	blobs, err := s.Blobs()
	if err != nil {
		t.Fatalf("Blobs: %v", err)
	}
	if len(blobs) != 1 {
		t.Fatalf("store holds %d blobs, want 1 (%v)", len(blobs), blobs)
	}
	nothingUnfinished(t, s)
	mu.Lock()
	defer mu.Unlock()
	if len(linkErrs) != 0 {
		t.Fatalf("a concurrent LinkBlob failed (rename-over window): %v", linkErrs)
	}
	for i := 1; i < len(inodes); i++ {
		if !os.SameFile(inodes[0], inodes[i]) {
			t.Fatalf("the published blob's inode changed under concurrent puts: a blob must be immutable")
		}
	}
}
