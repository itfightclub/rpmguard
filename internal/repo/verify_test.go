package repo

import (
	"crypto/sha1" //nolint:gosec // test vectors for the legacy "sha"/"sha1" checksum type
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
)

const verifyData = "<metadata>some primary bytes</metadata>"

func TestVerifyingReaderMatch(t *testing.T) {
	s1 := sha1.Sum([]byte(verifyData)) //nolint:gosec // see import
	s256 := sha256.Sum256([]byte(verifyData))
	s512 := sha512.Sum512([]byte(verifyData))
	cases := []Checksum{
		{Type: "sha256", Value: hex.EncodeToString(s256[:])},
		{Type: "sha512", Value: hex.EncodeToString(s512[:])},
		{Type: "sha1", Value: hex.EncodeToString(s1[:])},
		{Type: "sha", Value: hex.EncodeToString(s1[:])}, // old createrepo name for sha1
		{Type: "SHA256", Value: hex.EncodeToString(s256[:])},
	}
	for _, c := range cases {
		r, err := NewVerifyingReader(strings.NewReader(verifyData), c)
		if err != nil {
			t.Fatalf("NewVerifyingReader(%s): %v", c.Type, err)
		}
		got, err := io.ReadAll(r)
		if err != nil {
			t.Errorf("%s: ReadAll error = %v, want nil", c.Type, err)
		}
		if string(got) != verifyData {
			t.Errorf("%s: data = %q, want %q", c.Type, got, verifyData)
		}
	}
}

func TestVerifyingReaderMismatch(t *testing.T) {
	sum := sha256.Sum256([]byte(verifyData))
	c := Checksum{Type: "sha256", Value: hex.EncodeToString(sum[:])}
	// One changed byte, and a truncated stream: both must fail at EOF.
	for name, data := range map[string]string{
		"changed":   strings.Replace(verifyData, "some", "same", 1),
		"truncated": verifyData[:len(verifyData)-1],
		"empty":     "",
	} {
		r, err := NewVerifyingReader(strings.NewReader(data), c)
		if err != nil {
			t.Fatalf("%s: NewVerifyingReader: %v", name, err)
		}
		_, err = io.ReadAll(r)
		if !errors.Is(err, ErrChecksumMismatch) {
			t.Errorf("%s: error = %v, want ErrChecksumMismatch", name, err)
		}
		var me *ChecksumMismatchError
		if !errors.As(err, &me) {
			t.Fatalf("%s: error %v is not a *ChecksumMismatchError", name, err)
		}
		if me.Want != c.Value || me.Type != "sha256" || len(me.Got) != 64 {
			t.Errorf("%s: mismatch = %+v, want Type sha256, Want %q and a 64-char Got", name, me, c.Value)
		}
	}
}

// The mismatch must be reported on every read after EOF too, so a caller that
// reads again can't mistake the stream for a clean end.
func TestVerifyingReaderMismatchSticks(t *testing.T) {
	r, err := NewVerifyingReader(strings.NewReader("x"), Checksum{Type: "sha256", Value: strings.Repeat("0", 64)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadAll(r); !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("first ReadAll error = %v, want ErrChecksumMismatch", err)
	}
	if _, err := r.Read(make([]byte, 1)); !errors.Is(err, ErrChecksumMismatch) {
		t.Errorf("Read after mismatch error = %v, want ErrChecksumMismatch", err)
	}
}

func TestVerifyingReaderBadChecksum(t *testing.T) {
	for name, c := range map[string]Checksum{
		"unknown type": {Type: "crc32", Value: "00000000"},
		"no type":      {Type: "", Value: strings.Repeat("0", 64)},
		"empty value":  {Type: "sha256", Value: ""},
		"wrong length": {Type: "sha256", Value: strings.Repeat("0", 40)},
		"not hex":      {Type: "sha256", Value: strings.Repeat("z", 64)},
	} {
		if _, err := NewVerifyingReader(strings.NewReader(verifyData), c); err == nil {
			t.Errorf("%s: NewVerifyingReader error = nil, want an error", name)
		} else if errors.Is(err, ErrChecksumMismatch) {
			t.Errorf("%s: error = %v; a malformed checksum is not a mismatch", name, err)
		}
	}
}

// Errors from the underlying reader pass through unchanged and are not
// reported as a mismatch: "could not read" is not "corrupt".
func TestVerifyingReaderReadError(t *testing.T) {
	boom := errors.New("connection reset")
	r, err := NewVerifyingReader(io.MultiReader(strings.NewReader("abc"), errReader{boom}),
		Checksum{Type: "sha256", Value: strings.Repeat("0", 64)})
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.ReadAll(r)
	if !errors.Is(err, boom) || errors.Is(err, ErrChecksumMismatch) {
		t.Errorf("error = %v, want %v and not a mismatch", err, boom)
	}
}

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }

// librepo compares the text of the checksums, so dnf refuses a repository
// with upper-case hex or whitespace in repomd.xml (ADR 0007).
func TestVerifyingReaderExactText(t *testing.T) {
	sum := sha256.Sum256([]byte(verifyData))
	good := hex.EncodeToString(sum[:])
	for _, value := range []string{strings.ToUpper(good), " " + good, good + "\n"} {
		r, err := NewVerifyingReader(strings.NewReader(verifyData), Checksum{Type: "sha256", Value: value})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.ReadAll(r); !errors.Is(err, ErrChecksumMismatch) {
			t.Errorf("%q: error = %v, want ErrChecksumMismatch", value, err)
		}
	}
}

func TestChecksumVerify(t *testing.T) {
	sum := Checksum{Type: "sha256", Value: fmt.Sprintf("%x", sha256.Sum256([]byte("hello")))}
	for _, tc := range []struct {
		content string
		max     int64
		want    error
	}{{"hello", 5, nil}, {"hellO", 5, ErrChecksumMismatch}, {"hell", 5, ErrChecksumMismatch}, {"hello", 4, ErrTooLarge}} {
		n, err := sum.Verify(strings.NewReader(tc.content), tc.max)
		if !errors.Is(err, tc.want) || err == nil && n != 5 {
			t.Errorf("%q, max %d: %d, %v; want %v", tc.content, tc.max, n, err, tc.want)
		}
	}
}
