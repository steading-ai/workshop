## Landing work

Each unit of work is a skift node, and its number names the branch. Follow these steps exactly:

1. Branch `{{.project}}-<node number>` from a current `main`.
2. Commit small, coherent changes with conventional-commit messages.
3. Run `hk check --all` and the test labels the node names until they pass.
4. Rebase onto `main` and fast-forward `main` to the branch.
5. Never push. Never add a remote.

Acceptance criteria are commands. A node is done when each of its criteria runs and passes, not when the code looks finished.

## Test labels

Specs are Ginkgo and Gomega. Every spec carries a label saying what it needs to run. The foundation defines two, and a repository may define more in its own sections:

- `unit`: never reaches a container runtime;
- `integration`: needs emulators or other real tools.

Run them with `mise run test -- --label unit` (or `integration`).

## Markdown

One paragraph is one line. Don't wrap prose at any column.
