#!/bin/sh
set -eu

DATA_DIR="${0%/*}/../share/bld006-asset-bundle"
printf 'bundle=bld006-asset-bundle\n'
printf 'schema=%s\n' "$(wc -c < "$DATA_DIR/schema.json" | tr -d ' ')"
printf 'policy=%s\n' "$(wc -l < "$DATA_DIR/policy.toml" | tr -d ' ')"
