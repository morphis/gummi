package web

// routes registers every route of the contract (internal/webapi documents
// each body). Each area lives in its own file and registers itself, so the
// areas can be built independently without touching this one:
//
//	assets.go              the page itself
//	routes_identity.go     identity, pairing, the event stream
//	routes_approval.go     letting a waiting device in
//	routes_workspace.go    the rail
//	routes_session.go      a session: head, composer, answer, send, actions
//	routes_docs.go         a session's thread, live block, memory and stats; the fleet
//	routes_files.go        the workspace's files, opened in the browser
//	routes_term.go         a shell in the workspace (--terminal)
//	routes_create.go       the new-session form
//	routes_schedules.go    schedules and heartbeats
//	routes_curator.go      the skill pack and its curator
//	routes_firstrun.go     the first-run setup
//	routes_system.go       doctor, restart and the workspace's settings
//	routes_push.go         Web Push subscriptions
//	routes_attachments.go  image upload and serve
//	routes_transcribe.go   voice transcription proxy (Puder / OpenAI Realtime)
//
// Register authenticated routes with s.api and the few that answer without
// a cookie with s.public. Every write passes the same-origin check in
// Handler whichever it uses. A route not built yet answers notYet (501).
func (s *Server) routes() {
	s.assetRoutes()
	s.identityRoutes()
	s.workspaceRoutes()
	s.sessionRoutes()
	s.docsRoutes()
	s.fileRoutes()
	s.termRoutes()
	s.createRoutes()
	s.scheduleRoutes()
	s.channelRoutes()
	s.curatorRoutes()
	s.firstRunRoutes()
	s.systemRoutes()
	s.pushRoutes()
	s.attachmentRoutes()
	s.transcribeRoutes()
}
