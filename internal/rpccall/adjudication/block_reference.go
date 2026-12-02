package adjudication

import (
	"strconv"
	"strings"
)

// movingTags is the anchor-rewrite set: latest, safe, and finalized. It is
// not the spelling authority for every block reference in the repo. The
// other spellings stay local on purpose:
//
//   - methods.validateEIP1898Object / isMovingTag: same three tags are
//     anchored; pending remains local, earliest selects fixed height zero.
//   - methods.pendingTag: pending only, including case, JSON, and
//     {blockNumber: pending}. RejectPending uses rpc.IsPendingReference,
//     which recognizes that same pending shape.
//   - the facade's toBlockNumArg (and the typed BlockReceipts reference
//     prep): Geth negative numbers (-1 pending, -2 latest, -3 finalized,
//     -4 safe, -5 earliest as 0x0). Typed BlockByNumber(-1) is rejected in
//     blockByNegativeNumber and never reaches this set.
//
// Do not fold these into one cross-package table: pending is not a moving
// tag, and earliest is an explicit height for some entry points.
var movingTags = map[string]bool{
	"latest":    true,
	"safe":      true,
	"finalized": true,
}

func anchorRule(kind string, positions []int) string {
	if len(positions) == 0 {
		return kind
	}
	parts := make([]string, len(positions))
	for i, pos := range positions {
		parts[i] = strconv.Itoa(pos)
	}
	return kind + "@" + strings.Join(parts, ",")
}

func anchorFieldsRule(pos int, fields []string) string {
	return "height@" + strconv.Itoa(pos) + "." + strings.Join(fields, ",")
}
