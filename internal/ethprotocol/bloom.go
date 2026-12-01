package ethprotocol

// Audited implementation of EELS prague/bloom.py add_to_bloom and logs_bloom,
// commit b4520550591e1fdac0d18424f10c7d34e9cb3887 (CC0-1.0). Not generated.
// The first three 16-bit Keccak words select 11-bit positions in a 2048-bit
// bloom. Byte zero holds the most significant bits.
func (b *Bloom) Add(value []byte) {
	for _, bit := range bloomPositions(value) {
		b[255-bit/8] |= byte(1 << (bit % 8))
	}
}
func (b Bloom) Bytes() []byte { return append([]byte(nil), b[:]...) }

func BloomLookup(b Bloom, value interface{ Bytes() []byte }) bool {
	return BloomLookupBytes(b, value.Bytes())
}

// BloomLookupBytes is the native byte-slice query. A positive result is only
// possible membership, never a proof of a complete log or receipt set.
func BloomLookupBytes(b Bloom, value []byte) bool {
	for _, bit := range bloomPositions(value) {
		if b[255-bit/8]&byte(1<<(bit%8)) == 0 {
			return false
		}
	}
	return true
}

// bloomPositions is the single index definition for both construction and lookup.
func bloomPositions(value []byte) [3]uint {
	digest := Keccak(value)
	var positions [3]uint
	for i := range positions {
		positions[i] = (uint(digest[2*i])<<8 | uint(digest[2*i+1])) & 2047
	}
	return positions
}
