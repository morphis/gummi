// Package worktree manages the per-card git worktrees nested under
// .gummi/worktrees/: a session's branch and worktree are cut when it
// opens and the worktree is removed, branch kept, when it closes. An
// agent's home is home.go. It does no other git for a card: committing,
// pushing and opening pull requests are the session's own agent's.
package worktree
