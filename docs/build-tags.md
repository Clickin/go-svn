# Build Tag Registry

This registry separates implemented build tags from proposed tags described in
design documents.

## Implemented Tags

| Tag | Default | Effect | CI coverage |
| --- | --- | --- | --- |
| `gosvn_no_modernc` | Off | Omits the default `modernc.org/sqlite` registration for `.svn/wc.db` and `db/rep-cache.db`. Embedders can register a custom `database/sql` driver or pass a named driver through the existing APIs. | Build on Linux, macOS, and Windows; targeted no-default-driver rep-cache tests. |
| `gosvn_no_ssh` | Off | Omits the built-in pure-Go `x/crypto/ssh` SVN tunnel implementation. External `ssh` tunnel commands remain available. | Build and `rasvn` tests on Linux, macOS, and Windows. |
| `integration` | Off | Includes reference-server and integration-test sources. | Integration job; integration-tagged packages. |

## Standard Go Tags

Standard Go build constraints such as `windows`, `unix`, `darwin`, `linux`,
`!windows`, `js`, and `wasip1` are used for OS and platform-specific
implementations. They are not project feature switches.

## Proposed Tags

The design documents mention the following tags for planned subsystems. They
are not implemented as project-wide build switches until matching source files
and disabled/stub behavior exist.

| Proposed tag | Planned effect |
| --- | --- |
| `gosvn_no_sshd` | Remove native SSHD support. |
| `gosvn_no_ad` | Remove Active Directory and AD bind support. |
| `gosvn_no_pki` | Remove AD CS enrollment and PKI support. |
| `gosvn_no_krb5` | Remove Kerberos/GSSAPI/SPNEGO support. |
| `gosvn_no_oidc` | Remove OIDC/Bearer support. |
| `gosvn_no_opkssh` | Remove OpenPubkey SSH support. |
| `gosvn_no_pkcs12` | Remove PKCS#12 loading support. |
| `gosvn_no_osservice` | Remove native OS service support. |
| `gosvn_no_syslog` | Remove direct syslog transport support. |
| `gosvn_no_webui` | Remove the server Web UI. |

Before adding a proposed tag, implement:

1. Enabled and disabled source variants.
2. Tests for enabled and disabled behavior.
3. A focused CI build/test matrix entry.
4. Documentation in this registry.
