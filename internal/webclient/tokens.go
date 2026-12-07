package webclient

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/morphis/gummi/internal/atomicfile"
	"github.com/morphis/gummi/internal/config"
)

// TokenStore persists paired TUI device tokens outside the workspace's .gummi
// directory (in $XDG_CONFIG_HOME/gummi/tui-tokens.json, mode 0600) so a local
// TUI pairs once per workspace/origin and reconnects silently thereafter.
type TokenStore struct {
	path string
}

// DefaultTokenStore returns the TokenStore beside the user-level gummi config.
func DefaultTokenStore() (*TokenStore, error) {
	cfgPath, err := config.UserConfigPath()
	if err != nil {
		return nil, err
	}
	return NewTokenStore(filepath.Join(filepath.Dir(cfgPath), "tui-tokens.json")), nil
}

// NewTokenStore creates a TokenStore backed by path.
func NewTokenStore(path string) *TokenStore {
	return &TokenStore{path: path}
}

type tokenFile struct {
	Tokens map[string]string `json:"tokens"`
}

func tokenKey(workspaceRoot, origin string) string {
	return filepath.Clean(workspaceRoot) + "|" + strings.ToLower(strings.TrimSpace(origin))
}

// Get returns the saved token for workspaceRoot and origin, or "".
func (s *TokenStore) Get(workspaceRoot, origin string) string {
	if s == nil || s.path == "" {
		return ""
	}
	tf, err := s.read()
	if err != nil {
		return ""
	}
	return tf.Tokens[tokenKey(workspaceRoot, origin)]
}

// Set stores token for workspaceRoot and origin atomically with mode 0600.
func (s *TokenStore) Set(workspaceRoot, origin, token string) error {
	if s == nil || s.path == "" {
		return nil
	}
	tf, err := s.read()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if tf.Tokens == nil {
		tf.Tokens = map[string]string{}
	}
	tf.Tokens[tokenKey(workspaceRoot, origin)] = token
	return s.write(tf)
}

// Delete removes any saved token for workspaceRoot and origin.
func (s *TokenStore) Delete(workspaceRoot, origin string) error {
	if s == nil || s.path == "" {
		return nil
	}
	tf, err := s.read()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	key := tokenKey(workspaceRoot, origin)
	if _, ok := tf.Tokens[key]; !ok {
		return nil
	}
	delete(tf.Tokens, key)
	return s.write(tf)
}

func (s *TokenStore) read() (tokenFile, error) {
	b, err := os.ReadFile(s.path)
	if err != nil {
		return tokenFile{}, err
	}
	var tf tokenFile
	if err := json.Unmarshal(b, &tf); err != nil {
		return tokenFile{}, fmt.Errorf("parsing %s: %w", s.path, err)
	}
	return tf, nil
}

func (s *TokenStore) write(tf tokenFile) error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return fmt.Errorf("preparing %s: %w", filepath.Dir(s.path), err)
	}
	b, err := json.MarshalIndent(tf, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(s.path, append(b, '\n'), 0o600)
}
