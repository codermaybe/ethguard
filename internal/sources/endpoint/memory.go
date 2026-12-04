package endpoint

import (
	"runtime"
	"strings"
)

// RequiresWorkingDirectory is a borrowed lexical preflight. It never parses a
// URL, allocates a normalized spelling, or asks the OS for a working directory.
// Full syntax validation remains owned by Parse.
func RequiresWorkingDirectory(raw string) bool {
	return requiresWorkingDirectory(raw, runtime.GOOS == "windows")
}

func requiresWorkingDirectory(raw string, windows bool) bool {
	value := strings.TrimSpace(raw)
	uri := len(value) >= 6 && strings.EqualFold(value[:6], "ipc://")
	path := raw
	if uri {
		path = value[6:]
	}
	if namedPipePrefix(path) {
		return false
	}
	if uri {
		// IPC URI parsing produces a POSIX-leading path. On Windows this is a
		// current-volume root, not a volume-qualified absolute filesystem path.
		return windows || !strings.HasPrefix(path, "/")
	}
	if strings.HasPrefix(raw, "./") || strings.HasPrefix(raw, "../") || strings.HasPrefix(raw, `.\`) || strings.HasPrefix(raw, `..\`) {
		return true
	}
	if windows {
		if len(raw) >= 2 && isSlash(raw[0]) && isSlash(raw[1]) {
			return false
		}
		if len(raw) >= 2 && raw[1] == ':' {
			return len(raw) < 3 || !isSlash(raw[2])
		}
		return len(raw) > 0 && isSlash(raw[0])
	}
	// Drive-relative text is never accepted as a bounded absolute IPC input.
	return len(raw) >= 2 && raw[1] == ':' && (len(raw) < 3 || !isSlash(raw[2]))
}

func isSlash(b byte) bool { return b == '/' || b == '\\' }

func namedPipePrefix(value string) bool {
	const prefix = "//./pipe/"
	if len(value) < len(prefix) {
		return false
	}
	for i := range prefix {
		if prefix[i] == '/' {
			if !isSlash(value[i]) {
				return false
			}
			continue
		}
		b := value[i]
		if b >= 'A' && b <= 'Z' {
			b += 'a' - 'A'
		}
		if b != prefix[i] {
			return false
		}
	}
	return true
}
