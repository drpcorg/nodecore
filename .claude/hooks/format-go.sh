#!/usr/bin/env bash
# PostToolUse hook for Edit|Write: formats the Go file that was just changed.
file=$(jq -r '.tool_input.file_path // empty')
case "$file" in
*.go) [ -f "$file" ] && gofmt -w "$file" ;;
esac
exit 0
