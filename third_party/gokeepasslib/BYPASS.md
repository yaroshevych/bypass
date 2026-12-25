# Bypass changes to gokeepasslib

This directory contains gokeepasslib at upstream commit
`3449c873d8b3b5a154e051b31cd2c96a7cd9a6ee` (three commits after v3.7.2),
under its MIT license. Self-contained upstream tests are retained; tests that
require upstream vault or key fixtures were run separately against the local
clone, because this repository does not commit vaults or key files. Upstream supplies KDBX 4.1 and Argon2id support,
protected KDBX3 binaries, block integrity checks, corrected block splitting,
and gzip and base64 fixes.

Bypass retains these changes on top of upstream:

- Check the optional KDBX3 XML header hash and validate KDBX3 CBC padding and
  stream-start length. Missing header hashes remain accepted for compatibility.
- Avoid comparing KDBX3 encoded binary content to plaintext in deduplication;
  return the stored element for KDBX4 deduplication.
- Count and update attachment references in all top-level groups.
- Distinguish missing history limits from explicitly zero limits when decoding.
- Bound header, block, database, inner-header and decompressed sizes and KDF
  resource use; reject output that exceeds the corresponding content limits.
  The application compatibility limits are documented in `CLI.md`.
- Reject malformed inner-header fields, duplicate or missing KDF parameters,
  and invalid fixed-size values. Accept nonempty inner-header terminators used
  by interoperable KDBX4 files.
- Propagate random-source failures when generating KDBX headers, inner-header
  keys, and UUIDs instead of continuing with zeroed cryptographic material.

The KDBX3 header check, binary deduplication, multi-root attachment cleanup,
history defaults, and malformed inner-header handling are candidates for
upstream contributions. The numerical resource limits are Bypass policy and
would need a configurable design before proposing them upstream.
