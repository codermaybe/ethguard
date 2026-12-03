package http

import (
	"errors"
	"io"
)

var (
	errInvalidBodyLimit = errors.New("http: body limit cannot represent a bounded read")
	errInvalidBodyRead  = errors.New("http: body reader returned an invalid byte count")
)

// BodyReadCost bounds the byte-buffer capacities allocated by readBoundedBody,
// including its returned buffer. With M = limit+1, capacities double until the
// last growth, which may be clamped to M. All capacities before that last one
// sum to less than twice its predecessor, so their total is at most 3*M.
// This covers old/new overlap and even unreclaimed buffers from this read;
// allocator rounding, reader internals and envelope decoding are not included.
// A zero limit permits only the one-byte overflow probe. No allocation occurs.
func BodyReadCost(limit int64) (uint64, error) {
	if limit < 0 {
		return 0, errInvalidBodyLimit
	}
	maximum := uint64(limit) + 1
	if maximum > uint64(^uint(0)>>1) || maximum > ^uint64(0)/3 {
		return 0, errInvalidBodyLimit
	}
	return 3 * maximum, nil
}

// readBoundedBody returns at most limit+1 bytes, preserving capacity for its
// owner to charge. The extra byte detects overflow; HTTP classifies it. EOF
// becomes success, other read errors retain their prefix. The caller owns
// cancellation and Close through the HTTP response body; no worker is started.
func readBoundedBody(reader io.Reader, limit int64) ([]byte, error) {
	if _, err := BodyReadCost(limit); err != nil {
		return nil, err
	}
	maximum := int(limit) + 1
	body := make([]byte, 0, min(512, maximum))
	emptyReads := 0
	for len(body) < maximum {
		if len(body) == cap(body) {
			size := maximum
			if cap(body) <= maximum-cap(body) {
				size = 2 * cap(body)
			}
			grown := make([]byte, len(body), size)
			copy(grown, body)
			body = grown
		}
		n, err := reader.Read(body[len(body):cap(body)])
		if n < 0 || n > cap(body)-len(body) {
			return body, errInvalidBodyRead
		}
		body = body[:len(body)+n]
		if err != nil {
			if err == io.EOF {
				err = nil
			}
			return body, err
		}
		if n > 0 {
			emptyReads = 0
		} else {
			emptyReads++
			if emptyReads == 100 {
				return body, io.ErrNoProgress
			}
		}
	}
	return body, nil
}
