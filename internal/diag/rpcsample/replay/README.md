# Offline captured-content replay

Archived capture bytes and SHA-256 identities remain unchanged. The batch tests
exercise current request syntax checks, content admission, canonicalization, and
production resolvers over the complete recorded sample set. Their `Corroborated`
labels describe the sampled content comparison only.

These captures do not generally include a complete historical latest reference,
transaction inclusion header, or fee-history parent path. Reference establishment,
source-local binding, recovery, and complete current RPC execution are therefore
**unassessed** by captured-content replay. The replay never inserts a synthetic
ancestor or removes a production execution check to claim those steps passed.

The old `eth_blockNumber` median decision is no longer a current contract. Its
archive retains all bytes; tests check per-source quantity decoding and comparison
keys only. Current raw and typed `BlockNumber` project the same established
reference and are covered in the reference, facade, and integration tests.

The synthetic execution tests in `layers_test.go` use self-consistent complete
headers and the current production reference stage. Full transaction inclusion,
range binding, reorg, and observer behavior are exercised by facade/integration
fixtures that supply the required material. Captured `reference_context` tests
verify archive integrity and request identity, without expanding that evidence.
