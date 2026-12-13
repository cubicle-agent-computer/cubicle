Rename `get_user` to `fetch_user` everywhere in the `app` package, including every caller. Keep `get_user` working as a deprecated alias that emits a `DeprecationWarning`. Tests are in `tests/`.
