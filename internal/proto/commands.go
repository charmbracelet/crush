package proto

// CustomCommand is a prompt kept as a Markdown file in the user's or the
// project's commands folder. In Content, $NAME stands for the value of the
// argument with the ID NAME.
type CustomCommand struct {
	ID        string              `json:"id"`
	Content   string              `json:"content"`
	Arguments []MCPPromptArgument `json:"arguments,omitempty"`
}
