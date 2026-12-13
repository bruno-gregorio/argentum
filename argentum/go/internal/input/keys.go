package input

import "strings"

// Modifier bitmasks matching CDP Input.dispatchKeyEvent / Input.dispatchMouseEvent.
const (
	ModAlt   = 1
	ModCtrl  = 2
	ModMeta  = 4
	ModShift = 8
)

// KeySpec holds DOM KeyboardEvent + CDP virtual key fields for a key.
type KeySpec struct {
	Key                   string
	Code                  string
	WindowsVirtualKeyCode int
	NativeVirtualKeyCode  int
	Text                  string
	ModifierBit           int
}

var namedKeys = map[string]KeySpec{
	"backspace":   {Key: "Backspace", Code: "Backspace", WindowsVirtualKeyCode: 8, NativeVirtualKeyCode: 8},
	"tab":         {Key: "Tab", Code: "Tab", WindowsVirtualKeyCode: 9, NativeVirtualKeyCode: 9, Text: "\t"},
	"enter":       {Key: "Enter", Code: "Enter", WindowsVirtualKeyCode: 13, NativeVirtualKeyCode: 13, Text: "\r"},
	"return":      {Key: "Enter", Code: "Enter", WindowsVirtualKeyCode: 13, NativeVirtualKeyCode: 13, Text: "\r"},
	"shift":       {Key: "Shift", Code: "ShiftLeft", WindowsVirtualKeyCode: 16, NativeVirtualKeyCode: 16, ModifierBit: ModShift},
	"shiftleft":   {Key: "Shift", Code: "ShiftLeft", WindowsVirtualKeyCode: 16, NativeVirtualKeyCode: 16, ModifierBit: ModShift},
	"shiftright":  {Key: "Shift", Code: "ShiftRight", WindowsVirtualKeyCode: 16, NativeVirtualKeyCode: 16, ModifierBit: ModShift},
	"control":     {Key: "Control", Code: "ControlLeft", WindowsVirtualKeyCode: 17, NativeVirtualKeyCode: 17, ModifierBit: ModCtrl},
	"ctrl":        {Key: "Control", Code: "ControlLeft", WindowsVirtualKeyCode: 17, NativeVirtualKeyCode: 17, ModifierBit: ModCtrl},
	"controlleft": {Key: "Control", Code: "ControlLeft", WindowsVirtualKeyCode: 17, NativeVirtualKeyCode: 17, ModifierBit: ModCtrl},
	"controlright": {
		Key: "Control", Code: "ControlRight", WindowsVirtualKeyCode: 17, NativeVirtualKeyCode: 17, ModifierBit: ModCtrl,
	},
	"alt":      {Key: "Alt", Code: "AltLeft", WindowsVirtualKeyCode: 18, NativeVirtualKeyCode: 18, ModifierBit: ModAlt},
	"altleft":  {Key: "Alt", Code: "AltLeft", WindowsVirtualKeyCode: 18, NativeVirtualKeyCode: 18, ModifierBit: ModAlt},
	"altright": {Key: "Alt", Code: "AltRight", WindowsVirtualKeyCode: 18, NativeVirtualKeyCode: 18, ModifierBit: ModAlt},
	"meta":     {Key: "Meta", Code: "MetaLeft", WindowsVirtualKeyCode: 91, NativeVirtualKeyCode: 91, ModifierBit: ModMeta},
	"metaleft": {Key: "Meta", Code: "MetaLeft", WindowsVirtualKeyCode: 91, NativeVirtualKeyCode: 91, ModifierBit: ModMeta},
	"escape":   {Key: "Escape", Code: "Escape", WindowsVirtualKeyCode: 27, NativeVirtualKeyCode: 27},
	"esc":      {Key: "Escape", Code: "Escape", WindowsVirtualKeyCode: 27, NativeVirtualKeyCode: 27},
	"space":    {Key: " ", Code: "Space", WindowsVirtualKeyCode: 32, NativeVirtualKeyCode: 32, Text: " "},
	" ":        {Key: " ", Code: "Space", WindowsVirtualKeyCode: 32, NativeVirtualKeyCode: 32, Text: " "},
	"pageup":   {Key: "PageUp", Code: "PageUp", WindowsVirtualKeyCode: 33, NativeVirtualKeyCode: 33},
	"pagedown": {Key: "PageDown", Code: "PageDown", WindowsVirtualKeyCode: 34, NativeVirtualKeyCode: 34},
	"end":      {Key: "End", Code: "End", WindowsVirtualKeyCode: 35, NativeVirtualKeyCode: 35},
	"home":     {Key: "Home", Code: "Home", WindowsVirtualKeyCode: 36, NativeVirtualKeyCode: 36},
	"arrowleft": {
		Key: "ArrowLeft", Code: "ArrowLeft", WindowsVirtualKeyCode: 37, NativeVirtualKeyCode: 37,
	},
	"left":       {Key: "ArrowLeft", Code: "ArrowLeft", WindowsVirtualKeyCode: 37, NativeVirtualKeyCode: 37},
	"arrowup":    {Key: "ArrowUp", Code: "ArrowUp", WindowsVirtualKeyCode: 38, NativeVirtualKeyCode: 38},
	"up":         {Key: "ArrowUp", Code: "ArrowUp", WindowsVirtualKeyCode: 38, NativeVirtualKeyCode: 38},
	"arrowright": {Key: "ArrowRight", Code: "ArrowRight", WindowsVirtualKeyCode: 39, NativeVirtualKeyCode: 39},
	"right":      {Key: "ArrowRight", Code: "ArrowRight", WindowsVirtualKeyCode: 39, NativeVirtualKeyCode: 39},
	"arrowdown":  {Key: "ArrowDown", Code: "ArrowDown", WindowsVirtualKeyCode: 40, NativeVirtualKeyCode: 40},
	"down":       {Key: "ArrowDown", Code: "ArrowDown", WindowsVirtualKeyCode: 40, NativeVirtualKeyCode: 40},
	"insert":     {Key: "Insert", Code: "Insert", WindowsVirtualKeyCode: 45, NativeVirtualKeyCode: 45},
	"delete":     {Key: "Delete", Code: "Delete", WindowsVirtualKeyCode: 46, NativeVirtualKeyCode: 46},
	"f1":         {Key: "F1", Code: "F1", WindowsVirtualKeyCode: 112, NativeVirtualKeyCode: 112},
	"f2":         {Key: "F2", Code: "F2", WindowsVirtualKeyCode: 113, NativeVirtualKeyCode: 113},
	"f3":         {Key: "F3", Code: "F3", WindowsVirtualKeyCode: 114, NativeVirtualKeyCode: 114},
	"f4":         {Key: "F4", Code: "F4", WindowsVirtualKeyCode: 115, NativeVirtualKeyCode: 115},
	"f5":         {Key: "F5", Code: "F5", WindowsVirtualKeyCode: 116, NativeVirtualKeyCode: 116},
	"f6":         {Key: "F6", Code: "F6", WindowsVirtualKeyCode: 117, NativeVirtualKeyCode: 117},
	"f7":         {Key: "F7", Code: "F7", WindowsVirtualKeyCode: 118, NativeVirtualKeyCode: 118},
	"f8":         {Key: "F8", Code: "F8", WindowsVirtualKeyCode: 119, NativeVirtualKeyCode: 119},
	"f9":         {Key: "F9", Code: "F9", WindowsVirtualKeyCode: 120, NativeVirtualKeyCode: 120},
	"f10":        {Key: "F10", Code: "F10", WindowsVirtualKeyCode: 121, NativeVirtualKeyCode: 121},
	"f11":        {Key: "F11", Code: "F11", WindowsVirtualKeyCode: 122, NativeVirtualKeyCode: 122},
	"f12":        {Key: "F12", Code: "F12", WindowsVirtualKeyCode: 123, NativeVirtualKeyCode: 123},
	"minus":      {Key: "-", Code: "Minus", WindowsVirtualKeyCode: 189, NativeVirtualKeyCode: 189, Text: "-"},
	"-":          {Key: "-", Code: "Minus", WindowsVirtualKeyCode: 189, NativeVirtualKeyCode: 189, Text: "-"},
	"equal":      {Key: "=", Code: "Equal", WindowsVirtualKeyCode: 187, NativeVirtualKeyCode: 187, Text: "="},
	"=":          {Key: "=", Code: "Equal", WindowsVirtualKeyCode: 187, NativeVirtualKeyCode: 187, Text: "="},
	"comma":      {Key: ",", Code: "Comma", WindowsVirtualKeyCode: 188, NativeVirtualKeyCode: 188, Text: ","},
	",":          {Key: ",", Code: "Comma", WindowsVirtualKeyCode: 188, NativeVirtualKeyCode: 188, Text: ","},
	"period":     {Key: ".", Code: "Period", WindowsVirtualKeyCode: 190, NativeVirtualKeyCode: 190, Text: "."},
	".":          {Key: ".", Code: "Period", WindowsVirtualKeyCode: 190, NativeVirtualKeyCode: 190, Text: "."},
	"slash":      {Key: "/", Code: "Slash", WindowsVirtualKeyCode: 191, NativeVirtualKeyCode: 191, Text: "/"},
	"/":          {Key: "/", Code: "Slash", WindowsVirtualKeyCode: 191, NativeVirtualKeyCode: 191, Text: "/"},
	"semicolon":  {Key: ";", Code: "Semicolon", WindowsVirtualKeyCode: 186, NativeVirtualKeyCode: 186, Text: ";"},
	";":          {Key: ";", Code: "Semicolon", WindowsVirtualKeyCode: 186, NativeVirtualKeyCode: 186, Text: ";"},
}

// ResolveKey converts a key name or DOM code (e.g. "KeyW", "w", "ShiftLeft", "Space", "ArrowUp")
// into a complete KeySpec for CDP Input.dispatchKeyEvent.
func ResolveKey(name string) KeySpec {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" && name == " " {
		return namedKeys[" "]
	}
	lower := strings.ToLower(trimmed)
	if spec, ok := namedKeys[lower]; ok {
		return spec
	}
	if strings.HasPrefix(trimmed, "Key") && len(trimmed) == 4 {
		ch := trimmed[3]
		if ch >= 'A' && ch <= 'Z' {
			lowerCh := strings.ToLower(string(ch))
			return KeySpec{
				Key:                   lowerCh,
				Code:                  trimmed,
				WindowsVirtualKeyCode: int(ch),
				NativeVirtualKeyCode:  int(ch),
				Text:                  lowerCh,
			}
		}
	}
	if strings.HasPrefix(trimmed, "Digit") && len(trimmed) == 6 {
		d := trimmed[5]
		if d >= '0' && d <= '9' {
			return KeySpec{
				Key:                   string(d),
				Code:                  trimmed,
				WindowsVirtualKeyCode: int(d),
				NativeVirtualKeyCode:  int(d),
				Text:                  string(d),
			}
		}
	}
	if len(trimmed) == 1 {
		ch := trimmed[0]
		if ch >= 'a' && ch <= 'z' {
			upper := ch - 'a' + 'A'
			return KeySpec{
				Key:                   trimmed,
				Code:                  "Key" + string(upper),
				WindowsVirtualKeyCode: int(upper),
				NativeVirtualKeyCode:  int(upper),
				Text:                  trimmed,
			}
		}
		if ch >= 'A' && ch <= 'Z' {
			return KeySpec{
				Key:                   trimmed,
				Code:                  "Key" + trimmed,
				WindowsVirtualKeyCode: int(ch),
				NativeVirtualKeyCode:  int(ch),
				Text:                  trimmed,
			}
		}
		if ch >= '0' && ch <= '9' {
			return KeySpec{
				Key:                   trimmed,
				Code:                  "Digit" + trimmed,
				WindowsVirtualKeyCode: int(ch),
				NativeVirtualKeyCode:  int(ch),
				Text:                  trimmed,
			}
		}
	}
	return KeySpec{
		Key:  trimmed,
		Code: trimmed,
	}
}

// ModifiersMask converts modifier names ("alt", "ctrl"/"control", "meta", "shift") into a CDP bitmask.
func ModifiersMask(mods []string) int {
	mask := 0
	for _, m := range mods {
		switch strings.ToLower(strings.TrimSpace(m)) {
		case "alt":
			mask |= ModAlt
		case "ctrl", "control":
			mask |= ModCtrl
		case "meta", "cmd", "command", "super":
			mask |= ModMeta
		case "shift":
			mask |= ModShift
		}
	}
	return mask
}
