`authz.rules` and `authz.groups` are verbatim from Apache Subversion 1.15.0, `subversion/tests/libsvn_repos/` (Apache License 2.0). `parse.golden` follows `authz-test.c:test_authz_parse`, sorting hash entries by key.
Regenerate eval goldens from the repository root with `GOSVN_SVNAUTHZ=/path/to/svnauthz go test ./server/authz -run TestAccessOracle -update-authz-golden`.
