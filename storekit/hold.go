package storekit

import (
	"errors"
	"fmt"
	"io/fs"

	"golang.org/x/sys/unix"
)

// HoldBlob keeps a blob that no entry has: a sweep leaves it alone until release, or until this process ends, however
// it does. It is for content a running command still reads (D-STORE-7). Any number of holders can have one blob.
//
// Who stores the content first does both under Writing, or a sweep can come between the two. The lock is on the file of
// the blob, so the store gets no other file, and a holder keeps one file open for each blob.
func (s *Store) HoldBlob(dgst string) (release func() error, err error) {
	written, err := s.Writing()
	if err != nil {
		return nil, err
	}
	release, err = s.hold(dgst)
	if unlocked := written(); unlocked != nil {
		if release != nil {
			unlocked = errors.Join(unlocked, release())
		}
		return nil, errors.Join(err, fmt.Errorf("hold blob %s: %w", dgst, unlocked))
	}
	return release, err
}

func (s *Store) hold(dgst string) (release func() error, err error) {
	f, err := s.openBlob(dgst)
	if err != nil {
		return nil, fmt.Errorf("hold blob %s: %w", dgst, lost(err))
	}
	if err := unix.FcntlFlock(f.Fd(), unix.F_OFD_SETLK, &unix.Flock_t{Type: unix.F_RDLCK}); err != nil {
		return nil, errors.Join(fmt.Errorf("hold blob %s: %w", dgst, err), f.Close())
	}
	return f.Close, nil
}

// held says whether somebody holds a blob. It asks and takes no lock itself, so two that ask at once do not see each
// other. A blob that is not there is held by nobody.
func (s *Store) held(dgst string) (bool, error) {
	f, err := s.openBlob(dgst)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()
	other := unix.Flock_t{Type: unix.F_WRLCK}
	if err := unix.FcntlFlock(f.Fd(), unix.F_OFD_GETLK, &other); err != nil {
		return false, fmt.Errorf("who holds blob %s: %w", dgst, err)
	}
	return other.Type != unix.F_UNLCK, nil
}
