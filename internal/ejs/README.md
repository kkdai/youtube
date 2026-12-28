# internal/ejs

Embedded YouTube JavaScript challenge solver from [yt-dlp/ejs](https://github.com/yt-dlp/ejs) executed in pure Go via `github.com/dop251/goja`.

## Upstream

- Repository: https://github.com/yt-dlp/ejs
- Version: `0.9.0`
- Release: https://github.com/yt-dlp/ejs/releases/tag/0.9.0

## Embedded files (SHA-256)

- `yt.solver.core.min.js`: `0d53402acfb7633a0cef0f7721a4c6afcaf535e69b9929b3735cd91d86b4d304`
- `yt.solver.lib.min.js`: `e6fe4b2737342acc9d89fa5f92d396327f70e4eb440502559dd10698db4eeb92`

## How to update

1. Download `yt.solver.core.min.js` and `yt.solver.lib.min.js` from the desired release at https://github.com/yt-dlp/ejs/releases.
2. Replace the files in `internal/ejs/` byte-for-byte.
3. Update the version and SHA-256 checksums in this file (`shasum -a 256 internal/ejs/*.min.js`).
4. Check `package.json` in the upstream release for any changes to bundled library dependencies and update `THIRD_PARTY_LICENSES` if needed.
5. Run `go test ./...` and `go test -tags=integration ./internal/ejs`.

## Licenses

- `yt-dlp/ejs` 0.9.0: Unlicense
- `meriyah` 7.4.2 (bundled in `yt.solver.lib.min.js`): ISC License
- `astring` 1.9.0 (bundled in `yt.solver.lib.min.js`): MIT License

See [THIRD_PARTY_LICENSES](THIRD_PARTY_LICENSES) for the full license texts.
