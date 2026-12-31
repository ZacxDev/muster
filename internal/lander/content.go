package lander

import (
	"bytes"
	"compress/gzip"
	"io"
	"strings"
	"unicode"

	"github.com/ZacxDev/muster/internal/officership"
)

// What a change's text is compared by: the lines it adds and removes, without
// spaces, cut into overlapping pieces of pieceLen bytes. Two changes are alike
// when half of the shorter one's pieces are in the other. (Measured on a month
// of this repository's changes: 4 in 100 unrelated pairs are, and 7 in 100
// change mostly the same files.)
const (
	pieceLen = 8
	// pieceMin is how many pieces make a text at all: less says nothing.
	pieceMin = 48
	// contentMax bounds what is kept of one change.
	contentMax = 2 << 20
)

// contentOf is the text files' changes hold, compressed; nil for none.
func contentOf(files []officership.File) []byte {
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	n := 0
	for _, f := range files {
		for l := range strings.SplitSeq(f.Patch, "\n") {
			if (!strings.HasPrefix(l, "+") && !strings.HasPrefix(l, "-")) || n > contentMax {
				continue
			}
			l = strings.Map(func(r rune) rune {
				if unicode.IsSpace(r) {
					return -1
				}
				return r
			}, l[1:])
			n += len(l)
			_, _ = io.WriteString(z, l)
		}
	}
	if err := z.Close(); err != nil || n == 0 {
		return nil
	}
	return b.Bytes()
}

type pieces map[string]struct{}

func piecesOf(content []byte) (pieces, error) {
	out := pieces{}
	if len(content) == 0 {
		return out, nil
	}
	z, err := gzip.NewReader(bytes.NewReader(content))
	if err != nil {
		return nil, err
	}
	b, err := io.ReadAll(io.LimitReader(z, 2*contentMax))
	if err != nil {
		return nil, err
	}
	s := string(b)
	for i := 0; i+pieceLen <= len(s); i++ {
		out[s[i:i+pieceLen]] = struct{}{}
	}
	return out, nil
}

func (a pieces) alike(b pieces) bool {
	if len(a) > len(b) {
		a, b = b, a
	}
	if len(a) < pieceMin {
		return false
	}
	n := 0
	for x := range a {
		if _, ok := b[x]; ok {
			n++
		}
	}
	return 2*n >= len(a)
}
