package mcp

// instructions is the guide that clients receive when they connect.
const instructions = `Argentum is a Chromium browser. Each tab is a real page that keeps running, visible and focused, while you work in another.

Basic loop:
1. tab_create opens a URL. Pass its tab_id to the other tools; without one they use your newest tab. A page that your tab opens, such as a popup or a link to a new tab, becomes your newest tab: find it with tabs_list.
2. page_snapshot lists what is on the page, with a ref such as e12 for each element. Use screenshot when the look matters.
3. Act with mouse_click, key_press, and the other input tools. Prefer ref or selector to coordinates: the element is scrolled into view first. Take a new snapshot after the page changes, because it replaces the old refs.
4. wait_for waits for text or an element. navigate returns when the document is parsed, not when later content has loaded.

Typing: click the field, then send one key_press step per character with input_sequence. key accepts any single character or a name such as Enter.

Events: when a result ends with "pending_events", the page is waiting for you. Answer dialogs with dialog_handle, file pickers with file_chooser_respond, permissions with permission_respond, and logins with auth_respond. An open dialog blocks its page: tools that need the page fail until you answer it.

Agents: every agent and subagent opens its own tabs with tab_create and passes their tab_id in each call. Your agent ID decides which tabs, downloads, and logins you have. Clients that send no ID are all the agent "default" and share them. With an ID of its own, an agent cannot use other agents' tabs. The first agent uses the browser's main profile, which keeps its logins; others get a temporary one without extensions, unless the server runs with --mcp-isolated, where all do.

Scripts: eval_js cannot see the page's own variables unless world is "page". network_requests and console_messages start recording at their first call, so call them before the action you want to observe.

Close tabs you no longer need with tab_close.`

const (
	coordUnits  = "Unit of the coordinates: px (default), in CSS pixels from the top left of the viewport, or percent (0 to 100) of the viewport."
	resolutions = "Output size: 360p, 480p, 720p, 1080p, or native (the viewport's size). The page itself is not resized."
)

// paramDocs describes the tools' parameters, by "tool.parameter" or, for all other tools that have
// it, by "parameter".
var paramDocs = map[string]string{
	"tab_id":     "Tab to use. Defaults to your newest tab, which can be one that a page opened, or a new one if you have none.",
	"coord_unit": coordUnits,
	"ref":        "Element ref from page_snapshot, such as e12.",
	"selector":   "CSS selector. The first match is used, in the page first and then in its iframes.",
	"x":          "Horizontal position. Not needed with ref or selector.",
	"y":          "Vertical position. Not needed with ref or selector.",
	"button":     "left (default), right, or middle.",
	"max_width":  "Largest output width in pixels. Ignored with resolution.",
	"max_height": "Largest output height in pixels. Ignored with resolution.",
	"resolution": resolutions,

	"session_create.agent_id":    "Agent to become for the rest of this connection. Defaults to the current one. For an admin: the agent to create, without becoming it.",
	"session_create.session_key": "Name of the task. Each task of an agent has its own tab group. Becomes the default for later calls.",
	"session_create.proxy":       "Proxy for the new agent, such as socks5://127.0.0.1:1080. Gives it a browser context of its own. An error if the agent already exists with another proxy.",
	"session_create.state_json":  "State from session_export_state to import, as a JSON string.",
	"session_create.isolated":    "Whether a new agent gets its own temporary logins (true) or uses the main profile (false). Ignored if the agent already exists.",

	"session_list.agent_id":           "Admins only: list just this agent's sessions.",
	"session_close.agent_id":          "Agent to close. Only admins can name another agent.",
	"session_close.session_key":       "Task to close. Without it, all of the agent's tabs close, and its temporary logins are deleted.",
	"session_export_state.agent_id":   "Agent to export. Only admins can name another agent.",
	"session_import_state.agent_id":   "Agent to import into. Only admins can name another agent.",
	"session_import_state.state_json": "State from session_export_state, as a JSON string.",

	"tabs_list.session_key":       "List only this task's tabs.",
	"tab_create.url":              "Page to open. Defaults to about:blank.",
	"tab_create.session_key":      "Task whose tab group gets the tab. Defaults to the current one.",
	"tab_create.isolated":         "Same as in session_create. Ignored if the agent already exists.",
	"tab_close.tab_id":            "Tab to close.",
	"tab_activate.tab_id":         "Tab to bring to the front of its window.",
	"tab_transfer.tab_id":         "Tab to give away.",
	"tab_transfer.to_agent_id":    "Agent that gets the tab.",
	"tab_transfer.to_session_key": "Task of that agent that gets the tab. Defaults to default.",
	"tab_lock.tab_id":             "Tab to lock.",
	"tab_lock.ttl_ms":             "How long the lock lasts. Defaults to 30000.",
	"tab_unlock.tab_id":           "Tab to unlock.",

	"navigate.url":         "Address to open, including https://.",
	"navigate.wait_until":  "commit returns at once. Otherwise the call waits, for up to 15 seconds, until the document is parsed, and returns its HTTP status.",
	"reload.ignore_cache":  "Load everything again instead of using the cache.",
	"wait_for.text":        "Visible text to wait for. Case-sensitive. Ignored with selector.",
	"wait_for.selector":    "CSS selector to wait for.",
	"wait_for.duration_ms": "Just wait this long. Ignored with text or selector.",
	"wait_for.timeout_ms":  "When to give up with an error. Defaults to 10000.",

	"page_snapshot.include_boxes": "Add each element's position and size in CSS pixels, such as (x=8 y=8 w=100 h=20).",
	"dom_mirror.action":           "sync (default) writes the file, clear deletes it.",
	"dom_mirror.live":             "Also rewrite the file each time the page has had no changes for 200 ms. A page that keeps changing, such as a game, does not update it: use screenshot or stream_video_start there. Typing or ticking a box may not count as a change: call dom_mirror again.",
	"dom_mirror.prune":            "Leave out scripts, styles, comments, and long data: URIs. Defaults to true.",
	"dom_mirror.all":              "With action=clear, delete the files of all your tabs.",
	"dom_query.selector":          "CSS selector.",
	"dom_query.limit":             "Most elements to return. Defaults to 20.",
	"eval_js.expression":          "JavaScript to evaluate. A promise is awaited, and the result must be serializable as JSON.",
	"eval_js.world":               "isolated (default) sees the DOM but not the page's variables. page shares them, so the page can notice what the script changes.",
	"eval_js.frame":               "Ref or CSS selector of an <iframe> to evaluate in.",

	"screenshot.format":             "webp (default), png, or jpeg.",
	"screenshot.quality":            "1 to 100 for webp and jpeg. Defaults to 80.",
	"screenshot.full_page":          "Capture the whole page instead of the visible part.",
	"screenshot.element_ref":        "Capture only this element, by its ref. It is scrolled into view, and what does not fit in the viewport is left out.",
	"screenshot.selector":           "Capture only this element, by CSS selector. It is scrolled into view, and what does not fit in the viewport is left out.",
	"screenshot.clip":               "Capture only this area of the viewport: {x, y, width, height}, and optionally scale and coord_unit.",
	"screenshot.optimize_for_speed": "Encode faster, into a larger image.",
	"screenshot.return_mode":        "inline (default) returns the image, file saves it and returns file_path, both does both.",

	"key":                     "A single character, a key name such as Enter, ArrowUp, or Shift, or a DOM code such as KeyA.",
	"modifiers":               "Modifiers for this key: ctrl, shift, alt, or meta.",
	"key_down.repeat_ms":      "Interval between repeats until key_up. By default the key repeats as on a keyboard: after 500 ms, then every 33 ms, but not Shift, Ctrl, Alt, or Meta. 0 turns it off.",
	"key_up.key":              "The key given to key_down.",
	"key_press.hold_ms":       "How long to hold the key. It repeats meanwhile. By default it is held for 25 ms, without repeats.",
	"key_press.repeat_ms":     "Interval between repeats while held. Defaults to 50.",
	"mouse_move.steps":        "Number of movements on the way. Defaults to 1.",
	"mouse_move.duration_ms":  "Spread the steps over this time.",
	"mouse_down.x":            "Horizontal position. Defaults to the pointer's current one.",
	"mouse_down.y":            "Vertical position. Defaults to the pointer's current one.",
	"mouse_up.x":              "Horizontal position. Defaults to the pointer's current one.",
	"mouse_up.y":              "Vertical position. Defaults to the pointer's current one.",
	"mouse_click.click_count": "2 for a double click. Defaults to 1.",
	"mouse_click.hold_ms":     "How long to hold the button before releasing it. Defaults to 25.",
	"mouse_wheel.x":           "Horizontal position of the pointer. x and y default to 100 px.",
	"mouse_wheel.y":           "Vertical position of the pointer. x and y default to 100 px.",
	"mouse_wheel.delta_x":     "Pixels to scroll. Positive is right.",
	"mouse_wheel.delta_y":     "Pixels to scroll. Positive is down.",
	"mouse_wheel.steps":       "Number of wheel events to split the scroll into. Defaults to 1.",

	"start_x":                         "Horizontal position where the gesture starts.",
	"start_y":                         "Vertical position where the gesture starts.",
	"end_x":                           "Horizontal position where the gesture ends.",
	"end_y":                           "Vertical position where the gesture ends.",
	"drag_and_drop.start_ref":         "Element to drag, by ref, instead of start_x and start_y.",
	"drag_and_drop.end_ref":           "Element to drop on, by ref, instead of end_x and end_y.",
	"drag_and_drop.mode":              "auto (default) drags draggable elements as the browser does, and otherwise moves the pointer with the button held. pointer always does the latter. html5 fails if the element is not draggable.",
	"drag_and_drop.speed":             "slow, normal, fast, instant, or a number in pixels per second.",
	"drag_and_drop.speed_px_per_sec":  "Same as a numeric speed.",
	"drag_and_drop.step_delay_ms":     "Pause between movements. Ignored with a speed or duration_ms.",
	"drag_and_drop.steps":             "Number of movements. Chosen from the distance by default.",
	"drag_and_drop.duration_ms":       "Duration of the drag. Ignored with a speed.",
	"drag_and_drop.files":             "Absolute paths of local files to drop at the end position, instead of dragging from the page.",
	"input_sequence.steps":            "Steps to run in order. If one fails, the rest are skipped and all held keys are released.",
	"mouse_move_relative.dx":          "Pixels to move right, or left if negative.",
	"mouse_move_relative.dy":          "Pixels to move down, or up if negative.",
	"mouse_move_relative.steps":       "Number of movements to split it into.",
	"mouse_move_relative.duration_ms": "Spread the steps over this time.",
	"touch_swipe.steps":               "Number of movements. Defaults to 8.",
	"touch_swipe.duration_ms":         "Spread the steps over this time.",
	"touch_pinch.cx":                  "Horizontal center between the fingers, in CSS pixels.",
	"touch_pinch.cy":                  "Vertical center between the fingers, in CSS pixels.",
	"touch_pinch.start_dist":          "Distance between the fingers at the start, in CSS pixels.",
	"touch_pinch.end_dist":            "Distance at the end. Larger than start_dist zooms in.",
	"touch_pinch.steps":               "Number of movements. Defaults to 8.",
	"touch_pinch.duration_ms":         "Spread the steps over this time.",

	"dialog_configure.policy":          "pause_and_notify leaves dialogs open for dialog_handle, auto_accept and auto_dismiss answer them at once.",
	"dialog_handle.dialog_id":          "Dialog to answer, from pending_events. Defaults to the latest.",
	"dialog_handle.tab_id":             "Answer the latest dialog of this tab.",
	"dialog_handle.accept":             "true for OK, false for Cancel.",
	"dialog_handle.prompt_text":        "Text to enter in a prompt().",
	"file_chooser_respond.chooser_id":  "Picker to answer, from pending_events. Defaults to the latest.",
	"file_chooser_respond.tab_id":      "Answer the latest picker of this tab.",
	"file_chooser_respond.paths":       "Absolute paths of the chosen files, or of the folder or the file to save.",
	"file_chooser_respond.cancel":      "Close the picker without choosing.",
	"element_upload_files.paths":       "Absolute paths of the files.",
	"download_configure.mode":          "How to save downloads. Defaults to allowAndName.",
	"download_configure.dir":           "Folder for the files. Created if missing. Keeps the current one by default.",
	"download_action.download_id":      "Download from download_list or a download event.",
	"download_action.action":           "cancel stops an unfinished download, save_as moves a completed one.",
	"download_action.save_as_filename": "With save_as, an absolute path or a new name in the download folder.",
	"permission_respond.permission_id": "File access request to answer, from pending_events.",
	"permission_respond.origin":        "Site that the setting is for, such as https://example.com. Defaults to all sites.",
	"permission_respond.permission":    "Permission name as in navigator.permissions, such as geolocation or notifications, or file-system for the latest file access request.",
	"permission_respond.setting":       "granted, denied, or prompt (not for file access requests).",
	"auth_respond.auth_id":             "Login prompt to answer, from pending_events or navigate. Defaults to the latest.",
	"auth_respond.action":              "ProvideCredentials (default) or CancelAuth.",
	"auth_respond.username":            "User name.",
	"auth_respond.password":            "Password.",

	"tab_set_muted.muted":                 "true to silence the speakers, false to undo it.",
	"tab_zoom.zoom":                       "Zoom factor, such as 1.5. The page can notice it, and loses it when it navigates.",
	"viewport_resize.width":               "Width in CSS pixels.",
	"viewport_resize.height":              "Height in CSS pixels.",
	"viewport_resize.device_scale_factor": "Device pixel ratio. Defaults to 1.",
	"viewport_resize.mobile":              "Emulate a mobile device's viewport.",
	"find_in_page.query":                  "Text to look for. Case-insensitive.",
	"pdf_export.output_path":              "File to write. Defaults to a new temporary file.",

	"stream_video_start.codec":            "vp9 (default), av1, mjpeg, or webp.",
	"stream_video_start.fps":              "Most frames per second. Defaults to 15.",
	"stream_video_start.quality":          "1 to 100 for mjpeg and webp. Defaults to 75.",
	"stream_video_configure.stream_id":    "Stream from stream_video_start.",
	"stream_video_configure.fps":          "Most frames per second.",
	"stream_video_configure.bitrate_kbps": "Target bitrate in kbit/s.",
	"stream_video_start.bitrate_kbps":     "Target bitrate in kbit/s for vp9 and av1.",
	"stream_video_stop.stream_id":         "Stream to stop. Either this or tab_id is needed.",
	"stream_video_stop.tab_id":            "Stop this tab's stream.",
	"stream_video_burst.count":            "Number of frames. Defaults to 4.",
	"stream_video_burst.interval_ms":      "Time between frames. Defaults to 80.",
	"stream_video_burst.format":           "webp (default), png, or jpeg.",
	"stream_audio_start.format":           "ogg (Opus, default), wav, or pcm16.",
	"stream_audio_start.bitrate_kbps":     "Opus bitrate in kbit/s. Defaults to 48.",
	"stream_audio_start.sample_rate":      "Samples per second. Defaults to 48000.",
	"stream_audio_start.channels":         "Number of channels. Defaults to 2.",
	"stream_audio_stop.stream_id":         "Stream from stream_audio_start.",
	"mute_local_output":                   "Silence the speakers while capturing.",
	"audio_capture_clip.duration_ms":      "How long to record.",
	"audio_capture_clip.format":           "ogg (Opus, default) or wav.",

	"network_requests.limit":          "Return only the latest requests.",
	"network_request_body.request_id": "Request from network_requests.",
	"network_conditions.offline":      "Cut the tab's connection. Omit all settings to go back to normal.",
	"network_conditions.latency_ms":   "Delay to add to each request.",
	"network_conditions.download_bps": "Download limit in bytes per second. Unlimited by default.",
	"network_conditions.upload_bps":   "Upload limit in bytes per second. Unlimited by default.",
	"storage_get.kind":                "local (default) or session.",
}

// paramSchemas adds what is inside array and object parameters.
var paramSchemas = map[string]map[string]any{
	"modifiers":            {"items": map[string]any{"type": "string"}},
	"files":                {"items": map[string]any{"type": "string"}},
	"paths":                {"items": map[string]any{"type": "string"}},
	"input_sequence.steps": {"items": sequenceStepSchema()},
	"screenshot.clip": {"properties": map[string]any{
		"x":          describedParam("number", "Left edge."),
		"y":          describedParam("number", "Top edge."),
		"width":      describedParam("number", "Width."),
		"height":     describedParam("number", "Height."),
		"scale":      describedParam("number", "Scale of the image, on top of the device pixel ratio. Defaults to 1."),
		"coord_unit": describedParam("string", coordUnits),
	}},
}

func describedParam(kind, desc string) map[string]any {
	return map[string]any{"type": kind, "description": desc}
}

func sequenceStepSchema() map[string]any {
	return map[string]any{
		"type":     "object",
		"required": []string{"type"},
		"properties": map[string]any{
			"type": map[string]any{
				"type": "string",
				"enum": []string{
					"key_press", "key_down", "key_up", "mouse_click", "mouse_move", "mouse_down", "mouse_up",
					"mouse_wheel", "mouse_move_relative", "drag_and_drop", "wait",
				},
				"description": "What to do. Except for wait, steps take the parameters of the tool with the same name, but coordinates instead of refs and selectors.",
			},
			"at_ms":       describedParam("integer", "Start the step this long after the sequence began, or at once if that has passed."),
			"duration_ms": describedParam("integer", "Duration of a wait, mouse_move, mouse_move_relative, or drag_and_drop."),
			"key":         describedParam("string", "Key, as in key_press."),
			"modifiers":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "ctrl, shift, alt, or meta."},
			"hold_ms":     describedParam("integer", "How long key_press or mouse_click holds. Defaults to 25, or less if the next step has an earlier at_ms. A key_press right before another without at_ms is released at once."),
			"repeat_ms":   describedParam("integer", "Interval between repeats of key_down or a held key_press, as in those tools."),
			"x":           describedParam("number", "Horizontal position of a mouse step."),
			"y":           describedParam("number", "Vertical position of a mouse step."),
			"coord_unit":  describedParam("string", coordUnits),
		},
	}
}

// describeParams adds the descriptions to a tool's schema.
func describeParams(tool string, schema map[string]any) {
	props, _ := schema["properties"].(map[string]any)
	for name, raw := range props {
		prop, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		for _, key := range []string{name, tool + "." + name} { // The tool's own text wins.
			if doc := paramDocs[key]; doc != "" {
				prop["description"] = doc
			}
			for k, v := range paramSchemas[key] {
				prop[k] = v
			}
		}
	}
}
