package ethprotocol

import "testing"

func TestBloomIndependentEELSVectors(t *testing.T) {
	for _, tc := range readReferenceVectors(t).Blooms {
		t.Run(tc.Name, func(t *testing.T) {
			var bloom Bloom
			for _, log := range tc.Logs {
				bloom.Add(decodeHex(t, log.Address))
				for _, topic := range log.Topics {
					bloom.Add(decodeHex(t, topic))
				}
			}
			if bloom != BytesToBloom(decodeHex(t, tc.Bloom)) {
				t.Fatalf("bloom differs: %x", bloom.Bytes())
			}
			for _, log := range tc.Logs {
				if !BloomLookup(bloom, HexToAddress(log.Address)) {
					t.Fatal("missing address")
				}
				for _, topic := range log.Topics {
					if !BloomLookup(bloom, HexToHash(topic)) {
						t.Fatal("missing topic")
					}
				}
			}
			copied := bloom.Bytes()
			copied[0] ^= 0xff
			if copied[0] == bloom[0] {
				t.Fatal("Bytes aliases bloom")
			}
		})
	}
	if BloomLookupBytes(Bloom{}, []byte("absent")) {
		t.Fatal("empty bloom positive")
	}
}
