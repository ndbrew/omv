# Rules for agents working on omv

## Commits
- Conventional Commits title.
- Say concisely what changed and why.
- Split larger features into functional commits that are easy to review.

## Pull requests
- Open pull requests as drafts.
- Conventional Commits title.
- Describe what the change is for, why, and what matters from now on: breaking changes, limitations, design and assumptions.
- Link the issue with "Fixes #N" or "Relates to #N".

## Never
- Merge a pull request. A person reviews and merges.

## Safety
- Do not run `git worktree prune` or `git gc` in the real repository from a sandbox that may lack the fix for #26. Test in a scratch repository.
