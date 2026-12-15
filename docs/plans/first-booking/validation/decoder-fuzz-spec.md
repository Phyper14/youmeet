# Approved JSON decoder fuzz coverage

The December 11 follow-up adds executable coverage for the shared HTTP JSON decoder and complements the frozen first-booking test cases.

| Target | Input and precondition | Observable result | Intent |
| --- | --- | --- | --- |
| `FuzzDecodeJSONDoesNotPanic` | Arbitrary bytes through an HTTP request into a DTO with one required string. Seed empty, valid, size boundary, Unicode, NUL and invalid UTF-8. | The decoder returns or rejects the request without panicking. | Malformed customer input cannot crash the request path. |
| `FuzzDecodeJSONContract` | Generate a valid object from a bounded nonempty UTF-8 string, then construct invalid variants covering duplicate and unknown keys, invalid UTF-8, malformed or trailing JSON, required field, and the fixed 4 KiB body limit. Include Unicode and escaped NUL seeds. | The valid object decodes to the original value. The valid object also succeeds padded to 4,096 bytes. Each invalid variant, including a valid object padded to 4,097 bytes, returns an error. | Preserve the strict JSON contract independently of the booking route. |

Run each target separately. To falsify the panic target, introduce a panic on invalid UTF-8 in an isolated copy and observe a seed fail. To falsify the contract target, allow duplicate keys in an isolated copy and observe a seed fail. To verify the size oracle, raise the production cap in isolation and observe rejection of 4,097 bytes fail in both the decoder and login tests. Restore the mutations before collecting the final results.
