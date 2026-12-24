package usage

// Message is one message the user sent an agent: only that it was sent,
// when and in which project, never what it says.
type Message struct {
	Source  Source
	Key     string // the same message copied into another log has the same key
	Project string
	AtMs    int64
}

// CountsMessages says whether the agent's parser reports Messages. For the
// others the number isn't known, which is not zero.
func (s Source) CountsMessages() bool { return s == ClaudeCode || s == Codex }
