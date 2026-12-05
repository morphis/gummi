package engine

// Test-only views and shapes of a Conversation.

// clearAgent drops the session's backend handle: the shape a session has
// once its backend is gone (a restore, an idle-out).
func (s *Conversation) clearAgent() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.agentSess = nil
}

// appendUser records a user turn with no images.
func (s *Conversation) appendUser(text, by string) {
	s.appendUserImages(text, by, nil)
}

// resolverCount reports how many MCP call-waiters are still registered:
// there must be zero orphans after a session ends.
func (s *Conversation) resolverCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.resolvers)
}
