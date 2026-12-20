# Threat model

EthGuard checks execution RPC answers from caller-selected endpoints. An endpoint can be unavailable, stale, misconfigured or dishonest. Distinct URLs can share an operator, a backend or the same bad data. Agreement describes the observations under the configured rule, not Ethereum consensus or independent finality.

## Trusted inputs

The application controls configuration, process integrity and endpoint selection, including access to local IPC endpoints. Protect that configuration and the deployment environment. A client cannot tell whether an otherwise valid configuration was chosen by its operator or substituted by someone with the same permissions.

Membership is set at construction. A single endpoint selects forwarding; multiple endpoints use the method's support rule. Changing membership requires a new client. `ChainID` is optional: zero does not pin the client to an expected network. Even a matching chain ID is a provider claim, not authentication of a chain's history.

## Untrusted observations

| Situation | What must not follow |
| --- | --- |
| A member times out, is paused or returns malformed data | Removing it from the denominator or silently switching to forwarding |
| A source advertises a high tip or a `finalized` tag | Accepting its chain as authoritative or inferring freshness against the whole network |
| Sources agree on a well-formed object | Skipping required checks on the request, identity, position or contents |
| Sources disagree, or report different local pending states | Treating disagreement alone as proof of dishonesty or a transport failure |
| A response exceeds a limit or contains an invalid subtree | Accepting a valid prefix or counting a partial answer as a vote |
| A signed transaction's submission fails or times out | Concluding that no source received it; conversely, propagation does not establish inclusion |

The [execution design](design/README.md) explains how the client checks these boundaries, attributes faults and reports evidence. A valid answer can still be wrong if enough providers agree on a lie that the method cannot independently check.

## Outside the guarantee

The client does not establish operator independence, verify Ethereum consensus, re-execute transactions, or guarantee availability. It can broadcast caller-signed bytes and observe receipts. Key custody, signing, nonce coordination, fee policy, replacement and any decision to resubmit belong to the application.
