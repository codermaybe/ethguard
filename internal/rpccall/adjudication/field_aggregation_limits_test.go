package adjudication

import (
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"unsafe"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/rpc"
)

func fullFieldLimits() FieldAggregationLimits {
	return FieldAggregationLimits{MaxPathBytes: 1 << 20, MaxLeaves: 4096, MaxValueBytes: 1 << 20, MaxSourceRefs: 16384, MaxProjectionBytes: 1 << 20}
}

func requireFieldLimit(t *testing.T, err error, kind string) *FieldAggregationLimitError {
	t.Helper()
	var limit *FieldAggregationLimitError
	if !errors.Is(err, rpc.ErrMemoryBudget) || !errors.As(err, &limit) || limit.Kind != kind || errors.Is(err, rpc.ErrMalformedResponse) {
		t.Fatalf("error = %v, want local %s exhaustion", err, kind)
	}
	return limit
}

func TestFieldAggregationValueLengthsMatchMarshal(t *testing.T) {
	values := []any{"", "ascii", "\"\\\b\f\n\r\t", "\x00\x01\x1f<>&", "汉字🙂\u2028\u2029", "\xff\xfe", "\ufffd", true, false, nil, map[string]any{}, []any{}, json.Number("1"), json.Number("1.00"), json.Number("1e400"), json.Number("-900719925474099312345")}
	for i := 0; i < 256; i++ {
		values = append(values, string([]byte{byte(i)}))
	}
	for _, value := range values {
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		n, fits := fieldValueBytes(value)
		if !fits || n != uint64(len(raw)) {
			t.Fatalf("length(%q) = %d/%v, marshal length=%d", raw, n, fits, len(raw))
		}
	}
	// Decoder replacement produces valid UTF-8; charge the re-encoded leaf,
	// not six bytes per original invalid input byte or the wire spelling.
	for _, raw := range []string{"\"\xff\"", `"\ud800"`, `"\u003c\u2028"`} {
		value, err := decodeObservedJSON([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		encoded := mustMarshal(value)
		limits := fullFieldLimits()
		limits.MaxValueBytes = uint64(len(encoded))
		if _, err := AggregateFieldsWithLimits([]rpc.Observation{aggregateObservation("a", raw)}, 1, limits); err != nil {
			t.Fatalf("exact re-encoding budget: %v", err)
		}
		limits.MaxValueBytes--
		_, err = AggregateFieldsWithLimits([]rpc.Observation{aggregateObservation("a", raw)}, 1, limits)
		requireFieldLimit(t, err, "value bytes")
	}
}

func TestFieldAggregationPathChargesBeforeConstruction(t *testing.T) {
	for _, token := range []string{"", "/", "~", "a/~b", "汉字", strings.Repeat("~/", 128)} {
		parent := "/root"
		want := joinJSONPointer(parent, token)
		n, fits := fieldPointerBytes(parent, token)
		if !fits || n != uint64(len(want)) {
			t.Fatalf("pointer length = %d/%v, want %d", n, fits, len(want))
		}
		limits := fullFieldLimits()
		limits.MaxPathBytes = n
		usage := &fieldAggregationUsage{limits: limits}
		got, err := usage.join(parent, token)
		if err != nil || got != want || usage.pathBytes != n {
			t.Fatalf("exact join = %q/%v usage=%d", got, err, usage.pathBytes)
		}
		before := *usage
		got, err = usage.join(parent, token)
		requireFieldLimit(t, err, "path bytes")
		if got != "" || *usage != before {
			t.Fatal("rejected join produced a path or changed charged state")
		}
	}
	limits := fullFieldLimits()
	path := "/array"
	for _, index := range []int{0, 9, 10, math.MaxInt} {
		want := path + "/" + strconv.Itoa(index)
		limits.MaxPathBytes = uint64(len(want))
		usage := &fieldAggregationUsage{limits: limits}
		got, err := usage.joinIndex(path, index)
		if err != nil || got != want {
			t.Fatalf("index join = %q/%v, want %q", got, err, want)
		}
		usage = &fieldAggregationUsage{limits: limits, pathBytes: 1}
		before := *usage
		got, err = usage.joinIndex(path, index)
		requireFieldLimit(t, err, "path bytes")
		if got != "" || *usage != before {
			t.Fatal("rejected index changed state")
		}
	}
}

func TestFieldAggregationLeafChecksAreAtomic(t *testing.T) {
	for _, kind := range []string{"leaves", "value bytes", "source refs"} {
		limits := fullFieldLimits()
		usage := &fieldAggregationUsage{limits: limits}
		switch kind {
		case "leaves":
			usage.leaves = limits.MaxLeaves
		case "value bytes":
			usage.valueBytes = limits.MaxValueBytes
		case "source refs":
			usage.sourceRefs = limits.MaxSourceRefs
		}
		before := *usage
		requireFieldLimit(t, usage.visit("<", false), kind)
		if *usage != before {
			t.Fatalf("rejected %s visit charged a partial operation", kind)
		}
	}
	// Arithmetic refusal cannot wrap a nearly exhausted counter into success.
	requireFieldLimit(t, checkFieldCharge("leaves", math.MaxUint64, math.MaxUint64-1, 2), "leaves")
	requireFieldLimit(t, checkFieldCharge("leaves", 1, 2, 0), "leaves")
}

func TestAggregateFieldsWithLimitsMatchesOrdinary(t *testing.T) {
	for _, fixture := range aggregateBenchmarkCases() {
		t.Run(fixture.name, func(t *testing.T) {
			for _, quorum := range []int{1, 2, 3, 4} {
				want, wantErr := AggregateFields(fixture.observations, quorum)
				for _, limits := range []FieldAggregationLimits{{}, fullFieldLimits()} {
					got, err := AggregateFieldsWithLimits(fixture.observations, quorum, limits)
					if !reflect.DeepEqual(got, want) || aggregationErrorText(err) != aggregationErrorText(wantErr) {
						t.Fatalf("limited evaluation changed ordinary result: got=%+v/%v want=%+v/%v", got, err, want, wantErr)
					}
				}
			}
		})
	}
	for _, raw := range []string{`null`, `{}`, `[]`, `42`, `1e400`, `"<>&\u2028\ud800"`, `{"x":1,"x":2}`} {
		obs := []rpc.Observation{aggregateObservation("z", raw), aggregateObservation("a", raw)}
		want, wantErr := AggregateFields(obs, 2)
		got, err := AggregateFieldsWithLimits(obs, 2, fullFieldLimits())
		if !reflect.DeepEqual(got, want) || aggregationErrorText(err) != aggregationErrorText(wantErr) {
			t.Fatalf("root/identical contract changed for %s: %+v/%v", raw, got, err)
		}
	}
}

func TestAggregateFieldsWithLimitsCountsQuadraticPaths(t *testing.T) {
	key := strings.Repeat("~a/", 256)
	items := make([]string, 128)
	var total uint64
	root := joinJSONPointer("", key)
	total += uint64(len(root))
	for i := range items {
		items[i] = "0"
		total += uint64(len(root) + 1 + len(strconv.Itoa(i)))
	}
	raw := `{` + strconv.Quote(key) + `:[` + strings.Join(items, ",") + `]}`
	obs := []rpc.Observation{aggregateObservation("a", raw)}
	limits := fullFieldLimits()
	limits.MaxPathBytes = total - 1
	got, err := AggregateFieldsWithLimits(obs, 1, limits)
	requireFieldLimit(t, err, "path bytes")
	if !reflect.DeepEqual(got, Evaluation{}) {
		t.Fatal("path refusal returned partial votes")
	}
	limits.MaxPathBytes = total
	got, err = AggregateFieldsWithLimits(obs, 1, limits)
	if err != nil || len(got.Accepted) != len(items) {
		t.Fatalf("exact cumulative path budget = %+v/%v", got, err)
	}
	if total < 100*uint64(len(raw)) {
		t.Fatal("fixture lost its common-prefix amplification")
	}
}

func TestAggregateFieldsWithLimitsCountsRepeatedCandidates(t *testing.T) {
	for _, identical := range []bool{true, false} {
		obs := []rpc.Observation{aggregateObservation("c", `{"x":"<&"}`), aggregateObservation("b", `{"x":"<&"}`), aggregateObservation("a", `{"x":"<&"}`)}
		limits := fullFieldLimits()
		limits.MaxLeaves, limits.MaxSourceRefs = 3, 3
		limits.MaxPathBytes, limits.MaxValueBytes = 2, 14
		if !identical {
			// Same value and path but distinct wire bytes disable reuse.
			obs[1].Response.Answer.Result = []byte(` {"x":"<&"}`)
			limits.MaxPathBytes *= 3
			limits.MaxValueBytes *= 3
		}
		got, err := AggregateFieldsWithLimits(obs, 2, limits)
		if err != nil || len(got.Accepted) != 1 || len(got.Accepted[0].Sources) != 3 || got.Accepted[0].Sources[0].ID != "a" {
			t.Fatalf("exact identical=%v candidates: %+v/%v", identical, got, err)
		}
		for _, kind := range []string{"leaves", "source refs", "value bytes", "path bytes"} {
			limited := limits
			switch kind {
			case "leaves":
				limited.MaxLeaves--
			case "source refs":
				limited.MaxSourceRefs--
			case "value bytes":
				limited.MaxValueBytes--
			case "path bytes":
				limited.MaxPathBytes--
			}
			got, err := AggregateFieldsWithLimits(obs, 2, limited)
			requireFieldLimit(t, err, kind)
			if !reflect.DeepEqual(got, Evaluation{}) {
				t.Fatal("local limit returned partial evaluation")
			}
		}
	}
	// Empty root paths consume no path bytes but every root leaf and reused
	// source still consumes its visit/reference allowance.
	for _, raw := range []string{`null`, `{}`, `[]`, `true`, `1`, `""`} {
		limits := fullFieldLimits()
		limits.MaxLeaves = 1
		_, err := AggregateFieldsWithLimits([]rpc.Observation{aggregateObservation("a", raw), aggregateObservation("b", raw)}, 2, limits)
		requireFieldLimit(t, err, "leaves")
	}
}

func TestAggregateFieldsWithLimitsKeepsAbsentAndMalformedVotesOut(t *testing.T) {
	limits := fullFieldLimits()
	limits.MaxLeaves, limits.MaxSourceRefs = 1, 1
	failed := aggregateObservation("failed", `1`)
	failed.Response.Exchange = rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: errors.New("offline")}
	absent := aggregateObservation("absent", `1`)
	absent.Response.Answer.Result = nil
	obs := []rpc.Observation{aggregateObservation("good", `1`), failed, absent, aggregateObservation("bad", `{"x":1,"x":2}`)}
	got, err := AggregateFieldsWithLimits(obs, 3, limits)
	if err != nil || len(got.Accepted) != 0 || len(got.Diagnostics.Residuals) != 1 || len(got.Diagnostics.Residuals[0].Sources) != 1 || len(got.Malformed) != 1 || got.Malformed[0].Source.ID != "bad" {
		t.Fatalf("unavailable/malformed source voted or changed threshold: %+v/%v", got, err)
	}
}

func TestFieldAggregationLimitsValidateAndWorkset(t *testing.T) {
	zero := FieldAggregationLimits{}
	if err := zero.Validate(); err != nil {
		t.Fatal(err)
	}
	if n, err := FieldAggregationWorksetBytes(zero, 0, 0); n != 0 || err != nil {
		t.Fatalf("ordinary amount = %d/%v", n, err)
	}
	for _, mutate := range []func(*FieldAggregationLimits){
		func(l *FieldAggregationLimits) { l.MaxPathBytes = 0 },
		func(l *FieldAggregationLimits) { l.MaxLeaves = 0 },
		func(l *FieldAggregationLimits) { l.MaxValueBytes = 0 },
		func(l *FieldAggregationLimits) { l.MaxSourceRefs = 0 },
		func(l *FieldAggregationLimits) { l.MaxProjectionBytes = 0 },
		func(l *FieldAggregationLimits) { l.MaxPathBytes = math.MaxUint64 },
		func(l *FieldAggregationLimits) { l.MaxLeaves = uint64(math.MaxInt) },
		func(l *FieldAggregationLimits) { l.MaxValueBytes = math.MaxUint64 },
		func(l *FieldAggregationLimits) { l.MaxSourceRefs = uint64(math.MaxInt) },
		func(l *FieldAggregationLimits) { l.MaxProjectionBytes = uint64(jsonsafe.MaxBodyBytes) + 1 },
	} {
		limits := fullFieldLimits()
		mutate(&limits)
		if err := limits.Validate(); !errors.Is(err, rpc.ErrInvalidRequest) {
			t.Fatalf("invalid declaration accepted: %+v/%v", limits, err)
		}
		if _, err := AggregateFieldsWithLimits(nil, 1, limits); !errors.Is(err, rpc.ErrInvalidRequest) {
			t.Fatal("aggregator accepted invalid declaration")
		}
	}
	limits := fullFieldLimits()
	if strconv.IntSize == 64 {
		// Every scalar fits int; the combined experimental amount still does not.
		overflow := limits
		overflow.MaxPathBytes = uint64(math.MaxInt)
		if err := overflow.Validate(); !errors.Is(err, rpc.ErrInvalidRequest) {
			t.Fatalf("combined workset overflow accepted: %v", err)
		}
	}
	maxProjection := limits
	maxProjection.MaxProjectionBytes = uint64(jsonsafe.MaxBodyBytes)
	if err := maxProjection.Validate(); err != nil {
		t.Fatalf("maximum supported projection declaration rejected: %v", err)
	}
	for _, args := range []struct {
		n int
		r int64
	}{{0, 1}, {1, 0}, {-1, 1}, {1, -1}, {math.MaxInt, math.MaxInt64}} {
		if _, err := FieldAggregationWorksetBytes(limits, args.n, args.r); !errors.Is(err, rpc.ErrInvalidRequest) {
			t.Fatalf("workset(%d,%d) accepted: %v", args.n, args.r, err)
		}
	}
	base, err := FieldAggregationWorksetBytes(limits, 3, 4096)
	if err != nil {
		t.Fatal(err)
	}
	// Check independent per-unit charges, including source headers and the
	// declared canonical/decode allowance; these are reservation contracts.
	for _, tc := range []struct {
		change func(*FieldAggregationLimits)
		delta  uint64
	}{
		{func(l *FieldAggregationLimits) { l.MaxPathBytes++ }, 2},
		{func(l *FieldAggregationLimits) { l.MaxValueBytes++ }, 16},
		{func(l *FieldAggregationLimits) { l.MaxSourceRefs++ }, 12 * uint64(unsafe.Sizeof(rpc.SourceRef{}))},
		{func(l *FieldAggregationLimits) { l.MaxProjectionBytes++ }, 2 * (64 + 4*32 + 2)},
	} {
		more := limits
		tc.change(&more)
		n, err := FieldAggregationWorksetBytes(more, 3, 4096)
		if err != nil || n-base != tc.delta {
			t.Fatalf("workset marginal charge=%d/%v, want=%d", n-base, err, tc.delta)
		}
	}
	moreRaw, err := FieldAggregationWorksetBytes(limits, 3, 4097)
	if err != nil || moreRaw-base != 2*3*(1+64) {
		t.Fatalf("N raw/decode charge=%d/%v", moreRaw-base, err)
	}
	limits.MaxProjectionBytes = 5
	if err := limits.CheckProjectionBytes(5); err != nil {
		t.Fatal(err)
	}
	requireFieldLimit(t, limits.CheckProjectionBytes(6), "projection bytes")
}
