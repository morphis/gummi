package web

// The skill pack the curator tests write to is a git repository of its
// own, and every repository these tests build runs git with its own
// housekeeping off; see the package for what goes wrong otherwise.
import _ "github.com/morphis/gummi/internal/gittest"
