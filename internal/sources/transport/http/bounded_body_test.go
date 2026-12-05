package http

import (
	"bytes"
	"errors"
	"io"
	"math"
	"testing"
)

// Observe the whole backing capacity through each writable suffix. The reader
// has consumed exactly the prefix length when readBoundedBody calls it again.
// This checks allocations through the actual Read seam, without an allocator
// hook or mistaking the returned slice length for its retained capacity.
type bodyCapacityProbe struct {
	reader     *bytes.Reader
	step       int
	read       int
	capacities []int
}

func (p *bodyCapacityProbe) Read(dst []byte) (int, error) {
	capacity := p.read + cap(dst)
	if len(p.capacities) == 0 || capacity != p.capacities[len(p.capacities)-1] {
		p.capacities = append(p.capacities, capacity)
	}
	if p.step > 0 && len(dst) > p.step {
		dst = dst[:p.step]
	}
	n, err := p.reader.Read(dst)
	p.read += n
	return n, err
}

func TestBoundedBodyCapacityAndReadLimit(t *testing.T) {
	cases := []struct {
		name         string
		limit        int64
		length, step int
	}{
		{"empty", 4096, 0, 0},
		{"zero-empty", 0, 0, 0},
		{"zero-overflow", 0, 10, 0},
		{"one-exact", 1, 1, 0},
		{"one-overflow", 1, 20, 0},
		{"small-response-large-limit", 1 << 30, 7, 0},
		{"initial-buffer-full", 4096, 512, 0},
		{"below-growth-boundary", 4096, 1023, 0},
		{"at-growth-boundary", 4096, 1024, 0},
		{"above-growth-boundary", 4096, 1025, 0},
		{"cap-below-initial", 510, 900, 0},
		{"cap-at-initial", 511, 900, 0},
		{"cap-above-initial", 512, 900, 0},
		{"exact-cap", 4096, 4096, 0},
		{"cap-plus-one", 4096, 4097, 0},
		{"stops-after-extra-byte", 4096, 8192, 0},
		{"single-byte-reads", 4096, 8192, 1},
		{"short-reads", 4096, 4096, 7},
		{"several-growths", 32768, 40000, 313},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			input := bytes.Repeat([]byte("x"), tc.length)
			probe := &bodyCapacityProbe{reader: bytes.NewReader(input), step: tc.step}
			body, err := readBoundedBody(probe, tc.limit)
			want := min(tc.length, int(tc.limit)+1)
			if err != nil || !bytes.Equal(body, input[:want]) {
				t.Fatalf("read length/error = %d/%v, want %d/nil", len(body), err, want)
			}
			if probe.read != want || probe.reader.Len() != tc.length-want {
				t.Fatalf("consumed %d bytes, remaining %d; want %d/%d", probe.read, probe.reader.Len(), want, tc.length-want)
			}
			bound, err := BodyReadCost(tc.limit)
			if err != nil {
				t.Fatal(err)
			}
			var allocated uint64
			for _, capacity := range probe.capacities {
				if capacity <= 0 || int64(capacity) > tc.limit+1 {
					t.Fatalf("buffer capacities exceed read ceiling: %v", probe.capacities)
				}
				allocated += uint64(capacity)
			}
			if allocated > bound || cap(body) != probe.capacities[len(probe.capacities)-1] {
				t.Fatalf("capacity cost=%d bound=%d returned=%d allocations=%v", allocated, bound, cap(body), probe.capacities)
			}
			if tc.length < 512 && tc.limit >= 512 && cap(body) != 512 {
				t.Fatalf("small body retained capacity %d, want 512", cap(body))
			}
		})
	}
}

type boundedBodyReaderFunc func([]byte) (int, error)

func (f boundedBodyReaderFunc) Read(dst []byte) (int, error) { return f(dst) }

func TestBoundedBodyPreservesPartialReadsAndErrors(t *testing.T) {
	failure := errors.New("body interrupted")
	for _, tc := range []struct {
		name, prefix string
		readErr      error
	}{
		{"empty-eof", "", io.EOF},
		{"data-and-eof", "abc", io.EOF},
		{"empty-error", "", failure},
		{"data-and-error", "abc", failure},
		{"unexpected-eof", "abc", io.ErrUnexpectedEOF},
		{"overflow-and-error", "123456789", failure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			body, err := readBoundedBody(boundedBodyReaderFunc(func(dst []byte) (int, error) {
				calls++
				return copy(dst, tc.prefix), tc.readErr
			}), 8)
			wantErr := tc.readErr
			if errors.Is(wantErr, io.EOF) {
				wantErr = nil
			}
			if string(body) != tc.prefix || !errors.Is(err, wantErr) || calls != 1 {
				t.Fatalf("body/error/calls = %q/%v/%d", body, err, calls)
			}
		})
	}
}

func TestBoundedBodyNoProgressIsBounded(t *testing.T) {
	for _, prefix := range []string{"", "abc"} {
		t.Run("prefix="+prefix, func(t *testing.T) {
			calls, empty := 0, 0
			body, err := readBoundedBody(boundedBodyReaderFunc(func(dst []byte) (int, error) {
				calls++
				if calls == 1 && prefix != "" {
					return copy(dst, prefix), nil
				}
				empty++
				return 0, nil
			}), 32)
			if string(body) != prefix || !errors.Is(err, io.ErrNoProgress) || empty != 100 {
				t.Fatalf("body/error/empty reads = %q/%v/%d", body, err, empty)
			}
		})
	}
}

func TestBoundedBodyProgressResetsEmptyReadCount(t *testing.T) {
	calls := 0
	body, err := readBoundedBody(boundedBodyReaderFunc(func(dst []byte) (int, error) {
		calls++
		if calls > 200 {
			return 0, io.EOF
		}
		if calls%100 == 0 {
			dst[0] = 'x'
			return 1, nil
		}
		return 0, nil
	}), 8)
	if string(body) != "xx" || err != nil || calls != 201 {
		t.Fatalf("body/error/calls = %q/%v/%d", body, err, calls)
	}
}

func TestBoundedBodyRejectsInvalidReaderCounts(t *testing.T) {
	for _, negative := range []bool{true, false} {
		body, err := readBoundedBody(boundedBodyReaderFunc(func(dst []byte) (int, error) {
			if negative {
				return -1, nil
			}
			return len(dst) + 1, nil
		}), 8)
		if len(body) != 0 || !errors.Is(err, errInvalidBodyRead) {
			t.Fatalf("invalid read body/error = %q/%v", body, err)
		}
	}
}

func TestBodyReadCostRejectsOverflowBeforeReading(t *testing.T) {
	largest := min(uint64(^uint(0)>>1), uint64(math.MaxUint64)/3) - 1
	for _, limit := range []int64{0, 1, 4096, DefaultBodyLimit, int64(largest)} {
		cost, err := BodyReadCost(limit)
		if err != nil || cost != 3*(uint64(limit)+1) {
			t.Fatalf("cost(%d) = %d/%v", limit, cost, err)
		}
	}
	for _, limit := range []int64{-1, math.MinInt64, math.MaxInt64, int64(largest) + 1} {
		cost, err := BodyReadCost(limit)
		if cost != 0 || !errors.Is(err, errInvalidBodyLimit) {
			t.Fatalf("cost(%d) = %d/%v", limit, cost, err)
		}
		body, err := readBoundedBody(boundedBodyReaderFunc(func([]byte) (int, error) {
			t.Fatal("invalid limit reached the body reader")
			return 0, io.EOF
		}), limit)
		if body != nil || !errors.Is(err, errInvalidBodyLimit) {
			t.Fatalf("read(%d) returned %v/%v", limit, body, err)
		}
	}
}
