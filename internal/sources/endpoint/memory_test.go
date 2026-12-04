package endpoint

import "testing"

func TestMemoryEndpointLexicalWorkingDirectory(t *testing.T) {
	for _, tc := range []struct {
		value         string
		unix, windows bool
	}{
		{"./geth.ipc", true, true}, {"../geth.ipc", true, true}, {`C:geth.ipc`, true, true}, {`C:`, true, true},
		{"/var/run/geth.ipc", false, true}, {`\geth.ipc`, false, true}, {`C:\geth.ipc`, false, false},
		{`\\host\share\geth.ipc`, false, false}, {`\\.\pipe\geth.ipc`, false, false},
		{`ipc://\\.\PIPE\geth.ipc`, false, false}, {"ipc:///var/run/geth.ipc", false, true},
		{"  ipc:///var/run/geth.ipc  ", false, true}, {"ipc://relative", true, true},
		{"https://example.invalid/path", false, false}, {"wss://example.invalid/path", false, false},
	} {
		if got := requiresWorkingDirectory(tc.value, false); got != tc.unix {
			t.Errorf("unix %q: %v", tc.value, got)
		}
		if got := requiresWorkingDirectory(tc.value, true); got != tc.windows {
			t.Errorf("windows %q: %v", tc.value, got)
		}
	}
	if allocations := testing.AllocsPerRun(10, func() { _ = requiresWorkingDirectory(`ipc://\\.\PIPE\geth.ipc`, true) }); allocations != 0 {
		t.Fatalf("lexical preflight allocates: %g", allocations)
	}
}
