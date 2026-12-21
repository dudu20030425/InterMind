package project

import "testing"

func TestStage61BDefaultMultipartLimits(t *testing.T) {
	limits := DefaultLimits()
	if limits.MaxZIPBytes != 20<<20 {
		t.Fatalf("MaxZIPBytes=%d", limits.MaxZIPBytes)
	}
	if DefaultMultipartBodyLimit() != 21<<20 {
		t.Fatalf("multipart body limit=%d", DefaultMultipartBodyLimit())
	}
	if DefaultTransportBodyLimit() != 22<<20 {
		t.Fatalf("transport body limit=%d", DefaultTransportBodyLimit())
	}
}
