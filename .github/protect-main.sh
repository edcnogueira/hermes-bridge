#!/usr/bin/env bash
set -euo pipefail

repo="${1:-edcnogueira/hermes-bridge}"
actions_app=15368

gh repo edit "$repo" --enable-squash-merge --enable-merge-commit=false --enable-rebase-merge=false --delete-branch-on-merge

gh api --method PUT "repos/$repo/branches/main/protection" --input - <<JSON
{
  "required_status_checks": {
    "strict": true,
    "checks": [
      {"context": "go", "app_id": $actions_app},
      {"context": "golangci-lint", "app_id": $actions_app},
      {"context": "govulncheck", "app_id": $actions_app},
      {"context": "gitleaks", "app_id": $actions_app},
      {"context": "shellcheck", "app_id": $actions_app},
      {"context": "python", "app_id": $actions_app},
      {"context": "luau", "app_id": $actions_app},
      {"context": "deploy", "app_id": $actions_app}
    ]
  },
  "enforce_admins": false,
  "required_pull_request_reviews": {
    "required_approving_review_count": 0,
    "dismiss_stale_reviews": true
  },
  "restrictions": null,
  "required_linear_history": true,
  "allow_force_pushes": false,
  "allow_deletions": false,
  "required_conversation_resolution": true
}
JSON
