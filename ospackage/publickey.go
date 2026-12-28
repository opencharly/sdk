package ospackage

import (
	"bytes"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
)

const (
	armorBegin = "-----BEGIN PGP PUBLIC KEY BLOCK-----"
	armorEnd   = "-----END PGP PUBLIC KEY BLOCK-----"
)

// publicKeys are the OpenPGP public keys a repository is signed with.
type publicKeys struct {
	armored     string   // all of them, as one block of text
	fingerprint []string // of each primary key, in upper-case hexadecimal digits
}

// readPublicKeys reads what the address of a key holds, armored or binary. Anything else, such as the page of an error,
// is refused.
func readPublicKeys(raw []byte) (publicKeys, error) {
	binaryForm := raw
	if bytes.Contains(raw, []byte(armorBegin)) {
		var err error
		if binaryForm, err = unarmor(string(raw)); err != nil {
			return publicKeys{}, err
		}
	}
	prints, err := fingerprints(binaryForm)
	if err != nil {
		return publicKeys{}, err
	}
	var text strings.Builder
	text.WriteString(armorBegin + "\n\n")
	for line := range slices.Chunk([]byte(base64.StdEncoding.EncodeToString(binaryForm)), 64) {
		text.Write(line)
		text.WriteByte('\n')
	}
	text.WriteString(armorEnd + "\n")
	return publicKeys{text.String(), prints}, nil
}

// unarmor is the content of every block of an armored text: a file may have one block for each key.
func unarmor(text string) ([]byte, error) {
	var keys []byte
	for {
		_, rest, found := strings.Cut(text, armorBegin)
		if !found {
			return keys, nil
		}
		block, after, closed := strings.Cut(rest, armorEnd)
		if !closed {
			return nil, errors.New("an armored block has no end")
		}
		text = after
		// The headers of a block end with an empty line, and a line that begins with `=` is its checksum.
		_, block, headed := strings.Cut(strings.ReplaceAll(block, "\r", ""), "\n\n")
		if !headed {
			return nil, errors.New("an armored block has no empty line below its headers")
		}
		var data strings.Builder
		for line := range strings.Lines(block) {
			if !strings.HasPrefix(line, "=") {
				data.WriteString(strings.TrimSpace(line))
			}
		}
		key, err := base64.StdEncoding.DecodeString(data.String())
		if err != nil {
			return nil, fmt.Errorf("an armored block: %w", err)
		}
		keys = append(keys, key...)
	}
}

// fingerprints walks the packets of a key file (RFC 9580, 4.2) and answers the fingerprint of each primary key (5.5.4).
func fingerprints(data []byte) ([]string, error) {
	var prints []string
	for len(data) > 0 {
		tag, body, rest, err := packet(data)
		if err != nil {
			return nil, err
		}
		data = rest
		if len(prints) == 0 && tag != 6 {
			return nil, errors.New("it does not begin with an OpenPGP public key")
		}
		if tag != 6 {
			continue
		}
		if len(body) == 0 {
			return nil, errors.New("an OpenPGP public key is empty")
		}
		switch version := body[0]; version {
		case 4:
			sum := sha1.Sum(slices.Concat([]byte{0x99}, binary.BigEndian.AppendUint16(nil, uint16(len(body))), body))
			prints = append(prints, strings.ToUpper(hex.EncodeToString(sum[:])))
		case 6:
			sum := sha256.Sum256(slices.Concat([]byte{0x9b}, binary.BigEndian.AppendUint32(nil, uint32(len(body))), body))
			prints = append(prints, strings.ToUpper(hex.EncodeToString(sum[:])))
		default:
			return nil, fmt.Errorf("an OpenPGP public key has the version %d, not 4 or 6", version)
		}
	}
	if len(prints) == 0 {
		return nil, errors.New("it has no OpenPGP public key")
	}
	return prints, nil
}

// packet is the first packet of data and what follows it.
func packet(data []byte) (tag byte, body, rest []byte, err error) {
	short := errors.New("it is no OpenPGP public key, or it is cut off")
	head := data[0]
	if head&0x80 == 0 {
		return 0, nil, nil, short
	}
	var size, at int // how many bytes the length has, and where it begins
	var length uint64
	if head&0x40 != 0 { // the current form
		tag = head & 0x3f
		if len(data) < 2 {
			return 0, nil, nil, short
		}
		switch first := int(data[1]); {
		case first < 192:
			length, at = uint64(first), 2
		case first < 224:
			if len(data) < 3 {
				return 0, nil, nil, short
			}
			length, at = uint64((first-192)<<8+int(data[2])+192), 3
		case first == 255:
			size, at = 4, 2
		default:
			return 0, nil, nil, errors.New("a packet of a key has no fixed length")
		}
	} else { // the legacy form
		tag = head >> 2 & 0x0f
		if head&3 == 3 {
			return 0, nil, nil, errors.New("a packet of a key has no fixed length")
		}
		size, at = 1<<(head&3), 1
	}
	if len(data) < at+size {
		return 0, nil, nil, short
	}
	for _, b := range data[at : at+size] {
		length = length<<8 + uint64(b)
	}
	at += size
	if uint64(len(data)-at) < length {
		return 0, nil, nil, short
	}
	end := at + int(length)
	return tag, data[at:end], data[end:], nil
}
