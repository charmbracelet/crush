package shell

import (
	"errors"
	"fmt"
	"strings"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// ParseMouse returns the mouse event that action, such as "click", and button,
// such as "left", describe at the cell and with the modifiers of mouse.
func ParseMouse(action, button string, mouse uv.Mouse) (uv.MouseEvent, error) {
	var err error
	if mouse.Button, err = parseMouseButton(button); err != nil {
		return nil, err
	}

	switch strings.ToLower(action) {
	case "click":
		if mouse.Button == uv.MouseNone {
			return nil, errors.New("mouse button is required for a click")
		}
		return uv.MouseClickEvent(mouse), nil
	case "release":
		if mouse.Button == uv.MouseNone {
			return nil, errors.New("mouse button is required for a release")
		}
		return uv.MouseReleaseEvent(mouse), nil
	case "wheel":
		if mouse.Button < uv.MouseWheelUp || mouse.Button > uv.MouseWheelRight {
			return nil, fmt.Errorf("wheel needs a wheel button (wheelup or wheeldown), got %q", button)
		}
		return uv.MouseWheelEvent(mouse), nil
	case "motion":
		return uv.MouseMotionEvent(mouse), nil
	case "":
		return nil, errors.New("mouse action is required (click, release, wheel, or motion)")
	default:
		return nil, fmt.Errorf("unknown mouse action %q", action)
	}
}

// parseMouseButton maps a button name onto an emulator button.
func parseMouseButton(name string) (uv.MouseButton, error) {
	switch strings.ToLower(name) {
	case "":
		return uv.MouseNone, nil
	case "left":
		return uv.MouseLeft, nil
	case "middle":
		return uv.MouseMiddle, nil
	case "right":
		return uv.MouseRight, nil
	case "wheelup", "wheel-up", "scrollup":
		return uv.MouseWheelUp, nil
	case "wheeldown", "wheel-down", "scrolldown":
		return uv.MouseWheelDown, nil
	case "wheelleft":
		return uv.MouseWheelLeft, nil
	case "wheelright":
		return uv.MouseWheelRight, nil
	default:
		return uv.MouseNone, fmt.Errorf("unknown mouse button %q", name)
	}
}

// modeAlternateScroll makes the wheel press the arrow keys in a full-screen
// program that does not ask for the mouse.
const modeAlternateScroll = ansi.DECMode(1007)

// mouseModes is how much of the mouse a program asks for with each mode. If
// several are set, the emulator goes by the last one.
var mouseModes = []struct {
	mode  ansi.Mode
	wants string
}{
	{modeAlternateScroll, "wheel"},
	{ansi.ModeMouseX10, "click"},
	{ansi.ModeMouseNormal, "click"},
	{ansi.ModeMouseHighlight, "click"},
	{ansi.ModeMouseButtonEvent, "drag"},
	{ansi.ModeMouseAnyEvent, "motion"},
}

// setMode records a mode of the emulator that the program sets or resets.
func (s *InteractiveSession) setMode(mode ansi.Mode, on bool) {
	for i, m := range mouseModes {
		if m.mode != mode {
			continue
		}
		if on {
			s.mouse.Or(1 << i)
		} else {
			s.mouse.And(^uint32(1 << i))
		}
	}
}

// Mouse returns how much of the mouse the program wants: "wheel" for the wheel
// alone, "click" for clicks and releases as well, "drag" for movement with a
// button held too, "motion" for all movement, or "" for nothing.
func (s *InteractiveSession) Mouse() string {
	wants := ""
	if s.Exited() {
		return wants
	}
	for i, m := range mouseModes {
		if s.mouse.Load()&(1<<i) != 0 && (m.mode != modeAlternateScroll || s.InAltScreen()) {
			wants = m.wants
		}
	}
	return wants
}
