package client

import "github.com/codermaybe/ethguard/ethapi"

// checkNativeFixedInputs preserves cheap fixed-width input errors before the
// general workset shape check. It only borrows top-level native arguments and
// never serializes, folds, copies or walks a dynamic object.
func checkNativeFixedInputs(params []any) error {
	for _, param := range params {
		var value, kind string
		var width int
		switch v := param.(type) {
		case ethapi.Address:
			value, kind, width = string(v), "address", 42
		case ethapi.Hash:
			value, kind, width = string(v), "hash", 66
		case *ethapi.Address:
			if v == nil {
				continue
			}
			value, kind, width = string(*v), "address", 42
		case *ethapi.Hash:
			if v == nil {
				continue
			}
			value, kind, width = string(*v), "hash", 66
		default:
			continue
		}
		valid := len(value) == width
		if valid {
			valid = value[0] == '0' && (value[1] == 'x' || value[1] == 'X')
		}
		if valid {
			for i := 2; i < len(value); i++ {
				b := value[i]
				if !(b >= '0' && b <= '9' || b >= 'a' && b <= 'f' || b >= 'A' && b <= 'F') {
					valid = false
					break
				}
			}
		}
		if !valid {
			return invalidFixedHexLength(kind, value, width)
		}
	}
	return nil
}
