package lua

import glua "github.com/yuin/gopher-lua"

// drawer is a function that draws the calls of a tool in the chat.
type drawer struct {
	p    *Plugin
	tool string
	fn   *glua.LFunction
}

// drawTool has fn draw the calls of a tool until the returned function is
// called.
func (p *Plugin) drawTool(tool string, fn *glua.LFunction) (remove func()) {
	return register(p, &p.m.drawers, &drawer{p: p, tool: tool, fn: fn})
}
