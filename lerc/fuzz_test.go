package lerc

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func FuzzDecode(f *testing.F) {
	files, _ := filepath.Glob("testdata/gen/*.lerc2")
	for i, fn := range files {
		if i%9 != 0 { // a representative subset keeps the seed corpus small
			continue
		}
		if b, err := os.ReadFile(fn); err == nil && len(b) < 8<<10 {
			f.Add(b)
		}
	}
	f.Add([]byte("Lerc2 "))
	old := maxBlobBytes
	maxBlobBytes = 1 << 22 // keep allocations for bogus headers small
	f.Cleanup(func() { maxBlobBytes = old })
	f.Fuzz(func(t *testing.T, data []byte) {
		// Most mutations of v3+ blobs only hit the checksum test; also decode
		// a copy with a fixed-up checksum to reach the deeper code paths.
		if hd, err := readHeader(data); err == nil && hd.version >= 3 && hd.blobSize <= len(data) {
			fixed := append([]byte(nil), data...)
			binary.LittleEndian.PutUint32(fixed[10:], fletcher32(fixed[14:hd.blobSize]))
			checkDecode(t, fixed)
		}
		checkDecode(t, data)
	})
}

func checkDecode(t *testing.T, data []byte) {
	info, infoErr := GetInfo(data)
	blobs, err := Decode(data)
	if err != nil {
		return
	}
	if infoErr != nil {
		t.Fatalf("Decode succeeded but GetInfo failed: %v", infoErr)
	}
	if len(blobs) == 0 {
		t.Fatal("no blobs without error")
	}
	b := blobs[0]
	if b.Width != info.Width || b.Height != info.Height || b.Depth != info.Depth || b.DataType != info.DataType {
		t.Fatal("blob does not match info")
	}
	for _, b := range blobs {
		if len(b.Data) != b.Width*b.Height*b.Depth*b.DataType.Size() {
			t.Fatalf("data size %d", len(b.Data))
		}
		if b.Mask != nil && len(b.Mask) != b.Width*b.Height {
			t.Fatalf("mask size %d", len(b.Mask))
		}
	}
}
