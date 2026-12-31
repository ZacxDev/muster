package main

import (
	"strconv"
	"testing"
)

// controlWork is how much BenchmarkControl does; the linker sets it.
var controlWork = "100"

var sink []byte

func BenchmarkControl(b *testing.B) {
	work, err := strconv.Atoi(controlWork)
	if err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		for range work {
			sink = make([]byte, 256)
			for i := range sink {
				sink[i] = byte(i * len(sink))
			}
		}
	}
}
