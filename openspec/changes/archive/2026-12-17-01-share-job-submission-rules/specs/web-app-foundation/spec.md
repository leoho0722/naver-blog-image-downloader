## MODIFIED Requirements

### Requirement: Naver URL validator ported from mobile

The `url-validator.ts` service SHALL return `true` from `isValid(url)` exactly when `url` passes the article URL check of the `photo-jobs` requirement "Photo jobs accept only single Naver blog article URLs", and SHALL return `false` for every other string without throwing. The Web SHALL NOT accept an input that the Go or the Python backend rejects, and SHALL NOT reject an input that both backends accept; the shared cases in `contracts/job/blog_urls.json` SHALL be the record of that agreement. The Web unit tests for `url-validator.ts` SHALL read that file and check `isValid` against every case, and Web CI SHALL run when a file under `contracts/job/` changes. `normalize(url)` SHALL convert mobile URLs to desktop URLs by replacing the first `://m.blog.naver.com/`, written in lower case, with `://blog.naver.com/`, and leave the rest of the URL unchanged; a mobile host written with any upper-case letter is not converted. The backends store their own normalized URL, so `normalize` SHALL NOT be required to produce the backends' normalized URL.

#### Scenario: Valid desktop URL

- **WHEN** `isValid("https://blog.naver.com/user/12345")` is called
- **THEN** the function returns `true`

#### Scenario: Valid mobile URL normalized

- **WHEN** `normalize("https://m.blog.naver.com/user/12345")` is called
- **THEN** the function returns `"https://blog.naver.com/user/12345"`

#### Scenario: Invalid URL rejected

- **WHEN** `isValid("https://example.com/page")` is called
- **THEN** the function returns `false`

#### Scenario: Reject a URL that does not point to a single article

- **WHEN** `isValid` is called with a Naver Blog home page or another non-article URL
- **THEN** the function returns `false`

##### Example: article URL forms

| Input | Expected | Notes |
| ----- | -------- | ----- |
| `https://blog.naver.com/user/12345` | `true` | article path |
| `https://m.blog.naver.com/user/12345/?from=share#photos` | `true` | mobile host, trailing slash, query, and fragment |
| `https://blog.naver.com/PostView.naver?blogId=user&logNo=12345` | `true` | PostView.naver query |
| `https://m.blog.naver.com/PostView.nhn?logNo=12345&blogId=user&Redirect=Log` | `true` | PostView.nhn query in another order with another parameter |
| `https://blog.naver.com/user?Redirect=Log&logNo=12345` | `true` | blog ID path with `logNo` |
| `https://blog.naver.com/user?log%4Eo=12345` | `true` | parameter name is decoded before it is compared |
| `https://blog.naver.com/my_blog-1?logNo=12345` | `true` | blog ID with underscore and hyphen |
| `HTTPS://BLOG.NAVER.COM/user/12345` | `true` | scheme and host in upper case |
| `  https://blog.naver.com/user/12345  ` | `true` | surrounding whitespace |
| `https://blog.naver.com/user` | `false` | blog home page |
| `https://blog.naver.com` | `false` | no path |
| `https://blog.naver.com/user?logNo=1&logNo=2` | `false` | `logNo` repeated |
| `https://blog.naver.com/user?logNo=1&%6CogNo=2` | `false` | an encoded parameter name repeats `logNo` |
| `https://blog.naver.com/user?LOGNO=12345` | `false` | parameter names are case-sensitive |
| `https://blog.naver.com/user?logNo=123+45` | `false` | `+` in the query decodes to a space |
| `https://blog.naver.com/user#?logNo=12345` | `false` | `logNo` appears only in the fragment |
| `https://blog.naver.com/user?x=1#&logNo=12345` | `false` | `logNo` after `#` belongs to the fragment |
| `https://blog.naver.com/PostView.naver?blogId=user` | `false` | `logNo` missing |
| `https://blog.naver.com/PostView.naver/?blogId=user&logNo=12345` | `false` | PostView path with a trailing slash |
| `https://blog.naver.com/user/000` | `false` | `logNo` all zeros |
| `https://blog.naver.com/user/12a` | `false` | `logNo` not digits |
| `https://blog.naver.com/a/b/c` | `false` | three path segments |
| `https://blog.naver.com/user/12345//` | `false` | two trailing slashes |
| `https://blog.naver.com/x/../user/12345` | `false` | `..` segment is not resolved |
| `https://blog.naver.com/_user/12345` | `false` | blog ID starts with `_` |
| `http://blog.naver.com/user/12345` | `false` | not HTTPS |
| `httpſ://blog.naver.com/user/12345` | `false` | non-ASCII letter in the scheme |
| `https:blog.naver.com/user/12345` | `false` | missing `//` |
| `https://blog.naver.com:443/user/12345` | `false` | port |
| `https://name@blog.naver.com/user/12345` | `false` | user information |
| `https://blog.naver.com./user/12345` | `false` | trailing dot in host |
| `https://blog%2Enaver.com/user/12345` | `false` | `%` in host |
| `https://blog．naver.com/user/12345` | `false` | full-width dot in host |
| `https://blog.naver.com/user%2F1/12345` | `false` | encoded `/` in path |
| `https://blog.naver.com/user/12345#%zz` | `false` | malformed percent escape |
| `https://evil.example\@blog.naver.com/user/12345` | `false` | backslash |
| `https://blog.naver.com/user/12345?q=` followed by 2100 `a` characters | `false` | longer than 2048 bytes |

#### Scenario: Check the validator against the shared cases

- **GIVEN** `contracts/job/blog_urls.json`
- **WHEN** the Web unit tests for `url-validator.ts` run
- **THEN** `isValid` returns `true` for every case whose `normalized` is not `null` and `false` for every case whose `normalized` is `null`
