// 标量规范编码。方法声明以规范字节比较的数量和成功 DATA，使用这里返回的
// 规范 JSON；接纳检查、比较与最终值交付保持同一编码。
//
// 规范 QUANTITY 是 JSON 字符串：0x 加小写十六进制，无前导零，零写作 0x0。
// 已经拒绝前导零的数量继续拒绝，不折成同一个键。NormalizeWireQuantity 仍返回
// 十进制。那不是规范字节，也不能拿来反推 Value。
//
// 规范 DATA 是 JSON 字符串：0x 加小写十六进制，长度与字节数一致。DATA 的
// 前导零是内容，保留。0x00 不是 0x，也不是 0x0。
//
// 这些字符串用 encoding/json 的紧凑编码。本文件不编码对象、feeHistory、
// revert 信封、code、message 或区块。
package ethcodec

import "encoding/json"

// EncodeQuantity checks a wire QUANTITY and returns its canonical JSON string.
// Leading zeros are rejected, matching NormalizeWireQuantity. Methods that
// declare canonical-byte comparison use these bytes as their comparison key.
func EncodeQuantity(value json.RawMessage) (json.RawMessage, error) {
	text, err := CanonicalQuantity(value)
	if err != nil {
		return nil, err
	}
	return json.Marshal(text)
}

// EncodeData checks DATA and returns its canonical JSON string. Leading zeros
// are kept. Odd lengths and non-hex text fail.
func EncodeData(value json.RawMessage) (json.RawMessage, error) {
	text, err := NormalizeHexData(value)
	if err != nil {
		return nil, err
	}
	return json.Marshal(text)
}
