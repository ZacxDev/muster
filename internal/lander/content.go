package lander

import (
	"encoding/binary"
	"math"
	"slices"

	"github.com/ZacxDev/muster/internal/officership"
)

// What a change's text is compared by: a FINGERPRINT of the lines it adds and
// removes, spaces apart. The text is cut into overlapping pieces of eight bytes,
// each piece is hashed, and the smallest printMax hashes are kept. Two texts
// share as large a part of those as of their pieces, so a fingerprint stands for
// the text and is never longer than 32 KiB, however long the change is.
//
// Two changes are alike when half of the shorter one's pieces are in the other.
// (Measured on a month of this repository's changes: 5 in 100 unrelated pairs
// are, 7 in 100 change mostly the same files, and 8 in 100 are one or the other.)
const (
	printMax = 8192
	pieceLen = 8
	// pieceMin is how many pieces make a text at all: less says nothing.
	pieceMin = 48
	// sampleMin is how many of the shorter one's hashes must be small enough to
	// be compared with a much longer one's. Under it, nothing can be said: a
	// text of a few lines inside a change of hundreds of kilobytes.
	sampleMin = 8
)

// contentOf is the fingerprint of what files' changes hold, nil for none.
func contentOf(files []officership.File) []byte {
	keep := make([]uint32, 0, 2*printMax)
	limit := uint32(math.MaxUint32)
	squeeze := func() {
		slices.Sort(keep)
		if keep = slices.Compact(keep); len(keep) >= printMax {
			keep = keep[:printMax]
			limit = keep[printMax-1]
		}
	}
	var window uint64
	have := 0
	for _, f := range files {
		start, in := true, false // of a line; of a line that is added or removed
		for i := range len(f.Patch) {
			c := f.Patch[i]
			switch {
			case c == '\n':
				start = true
				continue
			case start:
				start, in = false, c == '+' || c == '-'
				continue
			case !in || c == ' ' || c == '\t' || c == '\r':
				continue
			}
			window = window<<8 | uint64(c)
			if have++; have < pieceLen {
				continue
			}
			if h := mix(window); h <= limit {
				if keep = append(keep, h); len(keep) == cap(keep) {
					squeeze()
				}
			}
		}
	}
	squeeze()
	if len(keep) < pieceMin {
		return nil
	}
	out := make([]byte, 0, 4*len(keep))
	for _, h := range keep {
		out = binary.LittleEndian.AppendUint32(out, h)
	}
	return out
}

// mix is splitmix64's, its upper half.
func mix(x uint64) uint32 {
	x += 0x9e3779b97f4a7c15
	x = (x ^ x>>30) * 0xbf58476d1ce4e5b9
	x = (x ^ x>>27) * 0x94d049bb133111eb
	return uint32((x ^ x>>31) >> 32)
}

// alike compares two fingerprints as they are stored.
func alike(a, b []byte) bool {
	at := func(p []byte, i int) uint32 { return binary.LittleEndian.Uint32(p[4*i:]) }
	na, nb := len(a)/4, len(b)/4
	if na < pieceMin || nb < pieceMin {
		return false
	}
	// A full one says nothing of hashes above its largest.
	limit := uint32(math.MaxUint32)
	if na == printMax {
		limit = min(limit, at(a, na-1))
	}
	if nb == printMax {
		limit = min(limit, at(b, nb-1))
	}
	i, j, both, ofA, ofB := 0, 0, 0, 0, 0
	for i < na || j < nb {
		x, y := uint32(math.MaxUint32), uint32(math.MaxUint32)
		if i < na {
			x = at(a, i)
		}
		if j < nb {
			y = at(b, j)
		}
		if min(x, y) > limit {
			break
		}
		if x == y && i < na && j < nb {
			both++
		}
		if x <= y && i < na {
			i++
			ofA++
		}
		if y <= x && j < nb {
			j++
			ofB++
		}
	}
	least := min(ofA, ofB)
	return least >= sampleMin && 2*both >= least
}
