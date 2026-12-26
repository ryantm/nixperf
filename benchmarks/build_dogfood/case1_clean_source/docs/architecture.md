# Architecture Notes

Documentation files in `docs/` are never read by `Makefile` or `gcc`.
With raw `src = ./.`, editing any file in `docs/` invalidates the derivation hash.
