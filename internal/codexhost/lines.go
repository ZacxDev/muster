package codexhost

import (
	"bytes"
	"errors"
	"io"
)

// maxLine is the longest line held in memory; a longer one is passed over.
// (Lines past 4 MiB are real: a generated image is written inline.)
const maxLine = 16 << 20

// backChunk is how much linesBackward reads at a time.
const backChunk = 256 << 10

// readAt reads up to n bytes at off; fewer at the end of the file.
func readAt(r io.ReaderAt, off, n int64) ([]byte, error) {
	buf := make([]byte, n)
	got, err := r.ReadAt(buf, off)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return buf[:got], nil
}

// wholeLines is the complete lines between off and size, about max bytes of
// them, and the offset after them. A last line with no newline is still being
// written and is left (next stays in front of it). One line longer than max is
// returned alone, or passed over with no data when it is longer than maxLine.
func wholeLines(r io.ReaderAt, off, size, max int64) (data []byte, next int64, err error) {
	if off >= size {
		return nil, off, nil
	}
	buf, err := readAt(r, off, min(size-off, max))
	if err != nil {
		return nil, off, err
	}
	if i := bytes.LastIndexByte(buf, '\n'); i >= 0 {
		return buf[:i+1], off + int64(i) + 1, nil
	}
	for pos := off + int64(len(buf)); pos < size; {
		chunk, err := readAt(r, pos, min(size-pos, backChunk))
		if err != nil || len(chunk) == 0 {
			return nil, off, err
		}
		if i := bytes.IndexByte(chunk, '\n'); i >= 0 {
			end := pos + int64(i) + 1
			if end-off > maxLine {
				return nil, end, nil
			}
			data, err = readAt(r, off, end-off)
			if err != nil || int64(len(data)) < end-off {
				return nil, off, err
			}
			return data, end, nil
		}
		pos += int64(len(chunk))
	}
	return nil, off, nil
}

// eachLine calls fn with every line of data (which wholeLines read at off) and
// the offset just past it.
func eachLine(data []byte, off int64, fn func(line []byte, end int64)) {
	for len(data) > 0 {
		line, rest, _ := bytes.Cut(data, []byte{'\n'})
		off += int64(len(line)) + 1
		fn(line, off)
		data = rest
	}
}

// linesBackward calls fn with each complete line of r's first size bytes, the
// newest first, until fn returns false. start and end are the line's offsets,
// its newline included. next is the end of the newest complete line: where to
// read on from.
func linesBackward(r io.ReaderAt, size int64, fn func(line []byte, start, end int64) bool) (next int64, err error) {
	// buf is the file from lo, ending with the newline of the line looked for.
	// It starts as a newline past the end, which makes what follows the last
	// real newline (nothing, or a line being written) a line to skip.
	buf, lo, skip, first := []byte{'\n'}, size, true, true
	for {
		body := buf[:len(buf)-1]
		i := bytes.LastIndexByte(body, '\n')
		if i < 0 && lo > 0 {
			if len(body) > maxLine {
				skip, buf = true, buf[len(buf)-1:]
			}
			n := min(lo, max(backChunk, int64(len(buf))))
			chunk, err := readAt(r, lo-n, n)
			if err != nil {
				return next, err
			}
			if int64(len(chunk)) < n {
				return next, io.ErrUnexpectedEOF // the file shrank
			}
			buf = append(chunk, buf...)
			lo -= n
			continue
		}
		start := lo + int64(i) + 1
		if first {
			first, next = false, start
		} else if !skip && !fn(body[i+1:], start, lo+int64(len(buf))) {
			return next, nil
		}
		if start == 0 {
			return next, nil
		}
		skip, buf = false, buf[:i+1]
	}
}
