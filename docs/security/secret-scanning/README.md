# Secret scanning rules for OpenEverest tokens

OpenEverest has two kinds of opaque API token. Both have a fixed format that
secret scanners can recognise:

| Token | Prefix | Example |
| ----- | ------ | ------- |
| Personal access token | `openeverest_pat_` | `openeverest_pat_<id>_<secret><checksum>` |
| Session refresh token | `openeverest_rt_` | `openeverest_rt_<id>_<secret><checksum>` |

After the prefix:

- `<id>` is the token's record ID: 32 lowercase hexadecimal characters;
- `_` separates the ID from the secret;
- `<secret>` is 256 bits of randomness in base62 (`0-9A-Za-z`), padded with
  leading `0` to 43 characters;
- `<checksum>` is the CRC32 (IEEE) of `<id>_<secret>` in base62, padded with
  leading `0` to 6 characters.

The prefix is not part of the checksum. The server rejects a token with a bad
checksum before looking it up.

## Rules

- [`gitleaks.toml`](gitleaks.toml): a [gitleaks](https://github.com/gitleaks/gitleaks)
  config with one rule per token kind. It extends the default rules, so you can
  pass it to `gitleaks --config` as is, or copy its `[[rules]]` into your own
  config.
- [`trufflehog.yaml`](trufflehog.yaml): [TruffleHog](https://github.com/trufflesecurity/trufflehog)
  custom detectors, for `trufflehog --config`. They have no verification
  endpoint, so findings are reported as unverified.

`internal/tokenregistry/scanner_rules_test.go` compiles the regular expressions
of both files and checks that they match freshly generated tokens and none of a
set of near misses. Change the token format and the rules together.

## Checking a token offline

A regular expression cannot compute a CRC32, so the rules match any string of
the right shape. To tell a real token from a look-alike, check its checksum:

```python
import zlib

ALPHABET = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

def base62(n, width):
    out = ""
    while n:
        n, r = divmod(n, 62)
        out = ALPHABET[r] + out
    return out.rjust(width, "0")

def has_valid_checksum(token):
    body = token.split("_", 2)[2][:-6]  # <id>_<secret>, without the prefix
    return token[-6:] == base62(zlib.crc32(body.encode()), 6)
```

## If you find a leaked token

Revoke it. A refresh token is revoked by logging out of its session
(`POST /v1/auth/revoke`); personal access tokens are not issued yet.
