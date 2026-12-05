package engine

import (
	"fmt"
	"strings"

	"github.com/morphis/gummi/internal/coauthor"
	"github.com/morphis/gummi/internal/domain"
)

// repoInstructionsPrecedenceFreeform is the precedence between gummi and
// the instructions a session finds where it works: those govern craft,
// and the one thing gummi never does is still never done here.
const repoInstructionsPrecedenceFreeform = `Where you work may carry its own instructions too — an AGENTS.md,
CLAUDE.md, or equivalent, in the workspace or in a repository inside it —
and where you find them they are in force. Follow them for craft: build
commands, style, and test and review conventions. One thing stays
gummi's regardless of what they say: you never run another gummi. If
those instructions tell you to, say so rather than silently complying or
silently ignoring them.`

// freeformContractHint is what a session is told about where it is and
// how it will be steered. Every sentence of it is a fact about this session
// that the agent has no other way to learn.
func freeformContractHint(f domain.Session, workDir string) string {
	brief := f.Title
	if f.OneLiner != "" {
		brief += "\n\n" + f.OneLiner
	}
	return fmt.Sprintf(`You are working on %s, a session in the person's workspace. The
conversation you are in is the whole of its record, so say what you did
and what you did not in it.

What this session was opened for, in the words it was asked in. The
conversation may well have moved on from it; this is what it started as,
and it is here so you still have it after a restart:

%s

Your working directory is the workspace, the one directory every session
shares:

  %s

Other sessions work here too, now and before you. gummi makes nothing in
it for you — no branch, no worktree, no clone — and commits, pushes and
opens pull requests for nobody. Find your way the way you would in any
directory, and keep out of another session's way: work that changes a
repository here belongs in a worktree or clone of your own, unless the
person says otherwise. What earlier sessions learned is in the project
memory and the skills, and past_search finds what earlier sessions said
and did. Use the git, gh and credentials this environment already has;
if it lacks them, say so rather than working around it.

The person — or a session of theirs that started this one — is in this
conversation with you and steers it, and may not be watching: some turns
arrive on a clock. When the work is done, say so plainly rather than
looking for something else to improve.

To show the person an image (a screenshot, a chart, a render), write it
as a file and put ![description](path.png) in your reply on its own line,
the path relative to the workspace. The web page draws it in the thread;
a path outside the workspace is shown as a plain link.`,
		f.ID, indentBlock(brief, "  "), workDir)
}

// indentBlock prefixes every line of text with pad. It exists so a session's
// own words can be quoted into a hint as a block rather than run together
// with the instructions around them — a brief that reads as prose in the
// middle of a system prompt is a brief the model can mistake for one.
func indentBlock(text, pad string) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	for i, l := range lines {
		if strings.TrimSpace(l) == "" {
			lines[i] = ""
			continue
		}
		lines[i] = pad + l
	}
	return strings.Join(lines, "\n")
}

// coAuthorHint tells a session that writes commits what the co-author hook
// does to them (coauthor.UseCoAuthorHooks), or is "" when the workspace
// names no co-author or no hook adds one. It asks the session for nothing
// a repository's instructions could forbid: gummi adds the lines, and the
// session is told only so it neither removes them nor copies the habit.
func coAuthorHint() string {
	trailers := coauthor.CoAuthorTrailers()
	if len(trailers) == 0 || !coauthor.CoAuthorHookActive() {
		return ""
	}
	return "This workspace's settings name the co-authors of every commit made in it, and " +
		"gummi adds them itself: a git hook ends each commit message with these trailer lines.\n\n  " +
		strings.Join(trailers, "\n  ") +
		"\n\nWrite your commit messages as the repository's instructions say, without these " +
		"lines; do not remove them from a commit that carries them, and do not commit with " +
		"--no-verify. They are a person's setting, not attribution of yours: add no " +
		"Co-authored-by line and no other attribution yourself."
}
