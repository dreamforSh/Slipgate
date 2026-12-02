# Country flags

`3x2/<ISO 3166-1 alpha-2>.svg` are the 3:2 flags of
[country-flag-icons](https://gitlab.com/catamphetamine/country-flag-icons) 1.6.20 (npm package
`country-flag-icons`, MIT, see `LICENSE`), copied unchanged from the package's `3x2/` folder
(the minified files) without the regional subdivision flags.

They are minimal (about 0.7 KB each, 257 files, ~170 KB in total), contain no scripts, ids or
external references, and are loaded one by one on demand by `components/ui/CountryFlag.vue`
(`import.meta.glob` with `?raw`), so only the flags a page shows are downloaded.

To update: download the package tarball from the npm registry, verify its `integrity`, and copy
`package/3x2/*.svg` (minus `*-*.svg`) and `package/LICENSE` here.
