package methods

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/codermaybe/ethguard/rpc"
)

func workloadShapeError() error {
	return fmt.Errorf("method request shape exceeds reserved limits: %w", rpc.ErrMemoryBudget)
}

// requestQuantity reads an unsigned count from frozen JSON semantics.
func requestQuantity(value any) (uint64, error) {
	switch v := value.(type) {
	case string:
		if len(v) < 3 || !strings.HasPrefix(v, "0x") {
			return 0, fmt.Errorf("invalid quantity")
		}
		n, err := strconv.ParseUint(v[2:], 16, 64)
		if err != nil {
			return 0, fmt.Errorf("invalid quantity")
		}
		return n, nil
	case json.Number:
		n, err := strconv.ParseUint(string(v), 10, 64)
		if err != nil {
			return 0, fmt.Errorf("invalid quantity")
		}
		return n, nil
	default:
		return 0, fmt.Errorf("unsupported quantity type %T", value)
	}
}
