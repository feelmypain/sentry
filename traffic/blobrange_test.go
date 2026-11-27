package traffic

import (
	"math"
	"strings"
	"testing"
)

func TestClampBlobRange(t *testing.T) {
	cases := []struct {
		name           string
		offset, length int64
		size           int64
		wantOff, wantN int64
		wantEmpty      bool
	}{
		{"zero length means rest", 2, 0, 10, 2, 8, false},
		{"negative length means rest", 2, -1, 10, 2, 8, false},
		{"exact rest", 2, 8, 10, 2, 8, false},
		{"past end", 2, 100, 10, 2, 8, false},
		{"offset at end", 10, 4, 10, 10, 0, true},
		{"offset past end", 11, 4, 10, 11, 0, true},
		{"negative offset", -3, 4, 10, 0, 4, false},
		{"empty blob", 0, 10, 0, 0, 0, true},
		{"overflow length", 1, math.MaxInt64, 10, 1, 9, false},
		{"overflow length at zero", 0, math.MaxInt64, 10, 0, 10, false},
		{"max int64 offset", math.MaxInt64, 1, 10, math.MaxInt64, 0, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			off, n, empty := clampBlobRange(tc.offset, tc.length, tc.size)
			if off != tc.wantOff || n != tc.wantN || empty != tc.wantEmpty {
				t.Fatalf("got off=%d n=%d empty=%v, want off=%d n=%d empty=%v",
					off, n, empty, tc.wantOff, tc.wantN, tc.wantEmpty)
			}
		})
	}
}

func TestBlobRangeOverflowLengthClampsCleanly(t *testing.T) {
	tr, _ := openTraffic(t)
	body := []byte("HEAD" + strings.Repeat("x", maxInlineBody+16) + "TAIL")
	tr.record(newFlow("blob.example", "GET", "/big", nil, body, withRespType("text/plain")))

	var hash string
	if err := tr.DB().QueryRow(`SELECT resp_blob FROM exchange_bodies`).Scan(&hash); err != nil || hash == "" {
		t.Fatalf("read resp_blob: hash=%q err=%v", hash, err)
	}

	got, total, err := tr.BlobRange(hash, 4, math.MaxInt64)
	if err != nil {
		t.Fatalf("BlobRange overflow: %v", err)
	}
	if total != int64(len(body)) {
		t.Fatalf("total = %d, want %d", total, len(body))
	}
	if len(got) != len(body)-4 || !strings.HasSuffix(string(got), "TAIL") {
		t.Fatalf("got len=%d suffix=%q, want len=%d suffix=TAIL", len(got), string(got[max(0, len(got)-4):]), len(body)-4)
	}
}
