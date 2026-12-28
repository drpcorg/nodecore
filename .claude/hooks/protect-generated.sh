#!/usr/bin/env bash
# PreToolUse hook for Edit|Write: refuses to change a generated file.
file=$(jq -r '.tool_input.file_path // empty')
[ -f "$file" ] || exit 0
if head -n 5 "$file" | grep -Eq 'Code (was )?generated.*DO NOT EDIT'; then
	echo "$file is generated: change its source and regenerate it (make generate-networks for pkg/chains/chains_data.go, make stats-proto-gen for internal/stats/api, make provider-keys for internal/quorum/provider_keys.yaml)." >&2
	exit 2
fi
