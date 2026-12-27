#!/usr/bin/env bash
set -eu
url="https://example.com/#frag"
echo "http://example.com//x # not a comment"
echo 'a # b'
pattern=${HOME#/}
echo "$pattern"
cat <<'EOF'
# line inside heredoc
echo not-a-comment # data
EOF
echo done
