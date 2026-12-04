package c

import "testing"

func TestC(t *testing.T) {
	_ = "../a/testdata/f.bin"
	_ = "../a/testdata/sub/*.bin"
	_ = "testdata/*/../../x"
	_ = C()
}
