package response

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"unsafe"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/rpc"
)

// ExtensionSample owns the complete unknown members of one admitted source.
// Its source is stored once. Only final Core supporters may be collected.
type ExtensionSample struct {
	Source rpc.SourceRef
	fields []extensionValue
}

type extensionValue struct {
	path  string
	value json.RawMessage
}

// extensionWalker borrows decoded path segments and whole unknown values only
// for each callback. Production extraction uses the generated WalkUnknown.
type extensionWalker func(jsonsafe.Value, func([]string, jsonsafe.Value) error) error

type extensionMeasure struct{ entries, paths, values uint64 }

func extensionAdd(a, b uint64) (uint64, error) {
	if b > math.MaxUint64-a {
		return 0, fmt.Errorf("extension size overflows: %w", rpc.ErrMemoryBudget)
	}
	return a + b, nil
}

func pointerSize(parts []string) (uint64, error) {
	var size uint64
	for _, part := range parts {
		n, err := extensionAdd(uint64(len(part)), 1)
		if err != nil {
			return 0, err
		}
		for i := 0; i < len(part); i++ {
			if part[i] == '~' || part[i] == '/' {
				n, err = extensionAdd(n, 1)
				if err != nil {
					return 0, err
				}
			}
		}
		size, err = extensionAdd(size, n)
		if err != nil {
			return 0, err
		}
	}
	return size, nil
}

func encodePointer(parts []string, size int) string {
	var out strings.Builder
	out.Grow(size)
	for _, part := range parts {
		out.WriteByte('/')
		for i := 0; i < len(part); i++ {
			switch part[i] {
			case '~':
				out.WriteString("~0")
			case '/':
				out.WriteString("~1")
			default:
				out.WriteByte(part[i])
			}
		}
	}
	return out.String()
}

func (m *extensionMeasure) add(parts []string, value jsonsafe.Value) (uint64, error) {
	if len(parts) == 0 || value.Kind() == 0 {
		return 0, fmt.Errorf("invalid generated unknown member: %w", rpc.ErrInvalidOutcome)
	}
	pathBytes, err := pointerSize(parts)
	if err != nil {
		return 0, err
	}
	m.entries, err = extensionAdd(m.entries, 1)
	if err != nil {
		return 0, err
	}
	m.paths, err = extensionAdd(m.paths, pathBytes)
	if err != nil {
		return 0, err
	}
	m.values, err = extensionAdd(m.values, uint64(len(value.Raw())))
	if err != nil {
		return 0, err
	}
	return pathBytes, nil
}

// ExtractExtensions retains whole unknown members after official admission and
// method binding. The same generated concrete shapes own official membership;
// no secondary field table is compiled. It measures entries, escaped paths and
// token bytes before allocation, then copies every retained original value.
// The caller owns extraction timing and final source qualification.
func ExtractExtensions(method string, source rpc.SourceRef, value jsonsafe.Value) (ExtensionSample, error) {
	return extractExtensions(source, value, func(v jsonsafe.Value, visit func([]string, jsonsafe.Value) error) error {
		return WalkUnknown(method, v, visit)
	})
}

func extractExtensions(source rpc.SourceRef, value jsonsafe.Value, walk extensionWalker) (ExtensionSample, error) {
	if source.ID == "" || walk == nil || value.Kind() == 0 {
		return ExtensionSample{}, fmt.Errorf("invalid extension extraction input: %w", rpc.ErrInvalidOutcome)
	}
	var measured extensionMeasure
	if err := walk(value, func(parts []string, child jsonsafe.Value) error { _, err := measured.add(parts, child); return err }); err != nil {
		return ExtensionSample{}, err
	}
	if measured.entries > uint64(jsonsafe.MaxValues) || measured.paths > uint64(math.MaxInt) || measured.values > uint64(len(value.Raw())) || measured.entries > uint64(math.MaxInt)/uint64(unsafe.Sizeof(extensionValue{})) {
		return ExtensionSample{}, fmt.Errorf("invalid generated extension measure: %w", rpc.ErrInvalidOutcome)
	}
	sample := ExtensionSample{Source: source}
	if measured.entries == 0 {
		return sample, nil
	}
	sample.fields = make([]extensionValue, int(measured.entries))
	var copied extensionMeasure
	err := walk(value, func(parts []string, child jsonsafe.Value) error {
		pathBytes, err := copied.add(parts, child)
		if err != nil {
			return err
		}
		if copied.entries > measured.entries || copied.paths > measured.paths || copied.values > measured.values {
			return fmt.Errorf("generated extension walk changed: %w", rpc.ErrInvalidOutcome)
		}
		raw := make(json.RawMessage, len(child.Raw()))
		copy(raw, child.Raw())
		sample.fields[copied.entries-1] = extensionValue{path: encodePointer(parts, int(pathBytes)), value: raw}
		return nil
	})
	if err != nil {
		return ExtensionSample{}, err
	}
	if copied != measured {
		return ExtensionSample{}, fmt.Errorf("generated extension walk changed: %w", rpc.ErrInvalidOutcome)
	}
	return sample, nil
}

type extensionRef struct {
	sample int
	field  int
	digest [sha256.Size]byte
}

// CollectExtensions consumes only actual final Core supporters, without voting.
// Equal path/length/digest still requires full byte equality. Value ownership
// transfers from immutable samples; Clone provides delivery isolation.
func CollectExtensions(samples []ExtensionSample) (rpc.ExtensionSet, error) {
	return collectExtensions(samples, sha256.Sum256)
}

func collectExtensions(samples []ExtensionSample, digest func([]byte) [sha256.Size]byte) (rpc.ExtensionSet, error) {
	var count uint64
	for i, sample := range samples {
		if sample.Source.ID == "" {
			return rpc.ExtensionSet{}, fmt.Errorf("extension source has no identity: %w", rpc.ErrInvalidOutcome)
		}
		for _, previous := range samples[:i] {
			if previous.Source.ID == sample.Source.ID {
				return rpc.ExtensionSet{}, fmt.Errorf("duplicate extension source: %w", rpc.ErrInvalidOutcome)
			}
		}
		var err error
		count, err = extensionAdd(count, uint64(len(sample.fields)))
		if err != nil {
			return rpc.ExtensionSet{}, err
		}
	}
	maxEntry := max(uint64(unsafe.Sizeof(extensionRef{})), uint64(unsafe.Sizeof(rpc.ExtensionField{})), uint64(unsafe.Sizeof(rpc.SourceRef{})))
	if count > uint64(math.MaxInt)/maxEntry {
		return rpc.ExtensionSet{}, fmt.Errorf("extension records exceed addressable memory: %w", rpc.ErrMemoryBudget)
	}
	if count == 0 {
		return rpc.ExtensionSet{}, nil
	}
	refs := make([]extensionRef, int(count))
	pos := 0
	for i, sample := range samples {
		for j, field := range sample.fields {
			refs[pos] = extensionRef{sample: i, field: j, digest: digest(field.value)}
			pos++
		}
	}
	fieldOf := func(ref extensionRef) extensionValue { return samples[ref.sample].fields[ref.field] }
	slices.SortFunc(refs, func(a, b extensionRef) int {
		x, y := fieldOf(a), fieldOf(b)
		if n := cmp.Compare(x.path, y.path); n != 0 {
			return n
		}
		if n := cmp.Compare(len(x.value), len(y.value)); n != 0 {
			return n
		}
		if n := bytes.Compare(a.digest[:], b.digest[:]); n != 0 {
			return n
		}
		if n := bytes.Compare(x.value, y.value); n != 0 {
			return n
		}
		sa, sb := samples[a.sample].Source, samples[b.sample].Source
		if n := cmp.Compare(sa.Name, sb.Name); n != 0 {
			return n
		}
		if n := cmp.Compare(sa.URL, sb.URL); n != 0 {
			return n
		}
		return cmp.Compare(sa.ID, sb.ID)
	})
	same := func(a, b extensionRef) bool {
		x, y := fieldOf(a), fieldOf(b)
		return x.path == y.path && len(x.value) == len(y.value) && a.digest == b.digest && bytes.Equal(x.value, y.value)
	}
	groups := 1
	for i := 1; i < len(refs); i++ {
		if !same(refs[i-1], refs[i]) {
			groups++
		}
	}
	out := rpc.ExtensionSet{Fields: make([]rpc.ExtensionField, groups)}
	sources := make([]rpc.SourceRef, len(refs))
	group := 0
	for start := 0; start < len(refs); {
		end := start + 1
		for end < len(refs) && same(refs[start], refs[end]) {
			end++
		}
		field := fieldOf(refs[start])
		for i := start; i < end; i++ {
			sources[i] = samples[refs[i].sample].Source
		}
		out.Fields[group] = rpc.ExtensionField{Path: field.path, Value: field.value, Sources: sources[start:end:end]}
		group++
		start = end
	}
	return out, nil
}
