// Package canvastools holds the CANVAS_TOOLS schema Claude sees over MCP (list/read/create/update/link items on
// the canvas, and draw on it), and the small MCP tool-error shape used whenever a canvas call can't be carried out.
package canvastools

// Instructions go out in the MCP initialize answer. Claude Code puts them in the system prompt even while the tools
// themselves are deferred behind ToolSearch, so this is where the agent learns the canvas exists without being told.
const Instructions = "This session runs inside Drawa: the user is looking at a visual canvas where your session is one card " +
	"among notes, docs, diagrams, sketches, images and code windows. Use the canvas_* tools to draw, sketch, diagram, " +
	"annotate and show things there (load them with ToolSearch if deferred).\n" +
	"- Use the canvas on your own judgment: the user shouldn't have to ask for a drawing or name a tool. When a picture would explain " +
	"it better than text (how parts fit together, a flow or sequence, states, a data structure, a layout or UI idea, " +
	"before/after, a comparison of options), make it as part of your answer, then explain briefly in the chat. Don't offer first, and don't draw it in ASCII.\n" +
	"- Stay in the chat for short answers, facts, routine code edits, and anything a sentence or two makes clear. One good " +
	"picture beats several; don't decorate.\n" +
	"- Pick the tool by the job. canvas_create kind diagram (Mermaid): flowcharts, sequences, states, architecture, anything made of " +
	"boxes and arrows. canvas_draw: what Mermaid can't lay out, such as UI mockups, memory or data layouts, geometry, " +
	"timelines, rough ideas, and circling or pointing at something on the canvas. canvas_create kind image: screenshots you take. " +
	"Kind doc: long write-ups, plans and summaries. Notes: short callouts.\n" +
	"- When the user says \"this\", \"here\", \"what I drew\" or mentions the canvas, run canvas_list and canvas_read first: " +
	"pen drawings only show up in pictures. To answer about a spot on the canvas, mark it there with canvas_draw.\n" +
	"- Change an existing item with canvas_update (a drawing of yours with canvas_redraw) rather than adding a duplicate; show how " +
	"items relate with canvas_link. You can redraw or erase only your own drawings (canvas_erase_others, which the user " +
	"approves, when they ask you to erase others).\n" +
	"- A result may end with what changed on the canvas since your last call: go by that, not by what you remember."

// The colors, pen widths, fills and fonts of drawings as agents name them (COLORS, PEN_WIDTHS, FILLS and FONTS in canvas/core/drawshapes.ts).
var (
	drawColors = []string{"ink", "teal", "violet", "amber", "red", "blue", "green", "pink", "gray", "paper"}
	penWidths  = []string{"thin", "medium", "thick"}
	fills      = []string{"none", "light", "solid"}
	fonts      = []string{"plain", "hand"}
	anchors    = []string{"top-left", "top", "top-right", "left", "center", "right", "bottom-left", "bottom", "bottom-right"}
	noPicture  = map[string]any{"type": "boolean", "description": "false: leave the picture out of the answer (default true)"}
)

// Tools is CANVAS_TOOLS: the tool definitions served over MCP, and returned by tools/list.
var Tools = []map[string]any{
	{
		"name": "canvas_list",
		"description": "List what's on the user's canvas: the visual workspace this session lives on. Returns each item's id, kind " +
			"(session, note, doc, diagram, sketch, plan, snippet, image, file, files, run, git, github, agent, preview, group; the user " +
			"calls a doc a scratchpad and a sketch a whiteboard; a preview is a project file they opened; a group is a named frame " +
			"holding other windows), title, position and size in canvas " +
			`pixels, whether it's collapsed, and the part of the canvas the user sees now (user_sees). Your own session card is marked "you": true; items the user drew on ` +
			`(with the pen) are marked "drawnOn": true. Also lists the shapes and text drawn on the canvas (what you ` +
			`drew is marked "mine": true, a group of shapes as one "drawing": canvas_read lists what's in it) and the arrows drawn between items (from, to, label).`,
		"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
	},
	{
		"name": "canvas_read",
		"description": "Read one canvas item or drawing: its content as text (a note's text, a diagram's Mermaid source, a plan's markdown, a " +
			"snippet's text, a file node's path), plus a picture of it whenever the user drew on or over it, since drawings " +
			"never appear in the text. Sketches and images always come as a picture. Pass image: true to get a picture of any item. " +
			"A drawing gives its shapes with their ids, and a picture. Use the id from canvas_list (a prefix is enough).",
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id":    map[string]any{"type": "string"},
				"image": map[string]any{"type": "boolean", "description": "Also return a picture of the item as it looks"},
			},
			"required": []string{"id"},
		},
	},
	{
		"name": "canvas_create",
		"description": "Put something on the user's canvas, beside your session card (or beside another item). Use it when the user " +
			"asks to see, put, draw, pin or show something, or when a diagram, screenshot or write-up is clearer on the " +
			"canvas than in chat; keep short answers in chat. Kinds: note (short text shown large on the canvas, like a sticky note), doc (a Markdown window: " +
			"headings, lists, tables, code blocks, ```mermaid diagrams and > [!NOTE] callouts render; for write-ups, plans, " +
			"summaries you want to leave on the canvas), diagram (Mermaid source; " +
			"drawn, and the user can edit it), snippet (a small window of code, text or command output), image (a PNG, JPEG, " +
			"GIF or WebP file you saved, e.g. a screenshot you took of the app with a headless browser: pass its path). " +
			"The item gets an " +
			"arrow from your session. Returns the new item's id.",
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"kind": map[string]any{"type": "string", "enum": []string{"note", "doc", "diagram", "snippet", "image"}},
				"text": map[string]any{
					"type":        "string",
					"description": "The note's text, the doc's Markdown, the diagram's Mermaid source, or the snippet's content (not for image)",
				},
				"path":  map[string]any{"type": "string", "description": "Image only: the image file, absolute or relative to the project"},
				"title": map[string]any{"type": "string", "description": "Window title (doc, diagram, snippet, image; a doc defaults to its first heading)"},
				"type":  map[string]any{"type": "string", "enum": []string{"code", "text", "output"}, "description": "Snippet only (default code)"},
				"lang":  map[string]any{"type": "string", "description": "Snippet code language, e.g. ts, py"},
				"near":  map[string]any{"type": "string", "description": "Put it in the group this item id is in (none: in no group); it still goes beside your card"},
			},
			"required": []string{"kind"},
		},
	},
	{
		"name": "canvas_update",
		"description": "Change an existing item on the canvas in place: a diagram's Mermaid source (redrawn where it is), a note's " +
			"text, a doc's Markdown, a snippet's text (and its type and language); and a doc's, diagram's or snippet's title " +
			"(notes have none). When the user asks you to change something on the " +
			"canvas, update it rather than creating a new item. Read it first (canvas_read) to see its current content and " +
			"anything the user drew on it. Pass the whole new text, not a diff. Invalid Mermaid is refused and the diagram " +
			"stays as it was. An item the user is typing in right now is refused too: tell them what you'd change instead.",
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id":    map[string]any{"type": "string", "description": "The item's id from canvas_list (a prefix is enough)"},
				"text":  map[string]any{"type": "string", "description": "The full new content"},
				"title": map[string]any{"type": "string", "description": "A new window title (doc, diagram, snippet)"},
				"type":  map[string]any{"type": "string", "enum": []string{"code", "text", "output"}, "description": "Snippet only: change its type"},
				"lang":  map[string]any{"type": "string", "description": "Snippet code language, e.g. ts, py"},
			},
			"required": []string{"id"},
		},
	},
	{
		"name": "canvas_link",
		"description": "Draw an arrow between two canvas items (from -> to), optionally labelled, to show how they relate. It stays " +
			"attached as they move. Use ids from canvas_list: items, or drawings (shapes and text drawn on the canvas).",
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"from":  map[string]any{"type": "string"},
				"to":    map[string]any{"type": "string"},
				"label": map[string]any{"type": "string", "description": "A short label shown on the arrow"},
			},
			"required": []string{"from", "to"},
		},
	},
	{
		"name": "canvas_draw",
		"description": "Draw on the user's canvas with its own pen, shapes and text: sketches, UI mockups, memory and data layouts, " +
			"timelines, visual explanations, circles and arrows that point something out. Use it without being asked when a picture helps. The user can select, move, edit, erase and undo what you draw. For flowcharts and other " +
			"structured diagrams prefer canvas_create kind diagram. Units are canvas pixels, y goes down. Leave out x and y to put " +
			"the drawing in a free spot beside your card; pass them to say where its 0,0 goes (x: 0, y: 0 means the shapes use " +
			"canvas_list's coordinates, e.g. to circle an item; the marks don't move with that item). Later shapes go on top. " +
			"Returns a picture of the result (look at it, and fix what's off), warnings (text that overlaps or doesn't fit, a drawing the user can't see), " +
			"an id for the whole drawing and one per shape, for canvas_redraw, canvas_erase and canvas_read. For an arrow that stays attached to shapes or " +
			"windows use canvas_link.",
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"shapes": map[string]any{
					"type": "array", "minItems": 1, "maxItems": 200,
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"kind": map[string]any{"type": "string", "enum": []string{"pen", "arrow", "line", "rect", "ellipse", "diamond", "text", "row", "column"}, "description": "row and column place the shapes in them by their real size, so you don't work out coordinates or text widths; they nest"},
							"points": map[string]any{
								"type": "array", "minItems": 2, "maxItems": 500,
								"items":       map[string]any{"type": "array", "items": map[string]any{"type": "number"}, "minItems": 2, "maxItems": 2},
								"description": "pen, arrow: the [x, y] points it passes through, joined by a smooth curve (an arrow points at the last; repeat a pen's first to close it); line: its two ends",
							},
							"straight":  map[string]any{"type": "boolean", "description": "pen, arrow: join the points with straight lines instead of a curve"},
							"both_ends": map[string]any{"type": "boolean", "description": "arrow: a head at the start too"},
							"x":         map[string]any{"type": "number", "description": "rect, ellipse, diamond, text, row, column: left edge, or the point anchor names. Leave x and y out inside a row or column"},
							"y":         map[string]any{"type": "number", "description": "The same for the top edge"},
							"anchor":    map[string]any{"type": "string", "enum": anchors, "description": "Which point of the shape x and y are (default top-left). center puts it in the middle of a point; top, center and bottom also center a text's lines"},
							"shapes":    map[string]any{"type": "array", "minItems": 1, "items": map[string]any{"type": "object"}, "description": "row, column: what's in it, first to last; each has these same fields"},
							"gap":       map[string]any{"type": "number", "description": "row, column: space between shapes (default 16)"},
							"align":     map[string]any{"type": "string", "enum": []string{"start", "center", "end"}, "description": "row, column: how shapes of different sizes line up across it (default center)"},
							"w":         map[string]any{"type": "number", "description": "rect, ellipse, diamond: width (left out: fits the label); text: wrap it to this width"},
							"h":         map[string]any{"type": "number", "description": "rect, ellipse, diamond: height (left out: fits the label)"},
							"text":      map[string]any{"type": "string", "description": "text: what it says; rect, ellipse, diamond: a label centered in it, wrapped to fit its width (\\n breaks lines)"},
							"font":      map[string]any{"type": "string", "enum": fonts, "description": "hand is handwriting, which suits the hand-drawn shapes: use it for titles and labels; plain (default) for numbers and longer text"},
							"font_size": map[string]any{"type": "number", "description": "Text and labels (default 18; lines are 1.25 of it apart)"},
							"color":     map[string]any{"type": "string", "enum": drawColors, "description": "Each has a version for the light and the dark theme. Default ink (dark on light, light on dark); gray for secondary text; paper is the canvas's own color, for text on a solid fill or to cover something"},
							"size":      map[string]any{"type": "string", "enum": penWidths, "description": "Pen width (default medium)"},
							"fill":      map[string]any{"type": "string", "enum": fills, "description": "rect, ellipse, diamond: the inside; pen: the area it encloses, its end joined to its start. light is a see-through tint, solid is opaque (a label on it turns black or white to stay readable). Default none"},
							"repeat": map[string]any{
								"type":        "object",
								"description": "Draw it as a grid of copies, e.g. 100 dots: columns 10, rows 10, dx 20, dy 20 (at most 1000 shapes per call, copies included)",
								"properties": map[string]any{
									"columns": map[string]any{"type": "integer", "minimum": 1},
									"rows":    map[string]any{"type": "integer", "minimum": 1},
									"dx":      map[string]any{"type": "number", "description": "From one column to the next"},
									"dy":      map[string]any{"type": "number", "description": "From one row to the next"},
								},
							},
						},
						"required": []string{"kind"},
					},
				},
				"x":       map[string]any{"type": "number", "description": "Canvas x of the drawing's 0 (with y; leave both out for a free spot)"},
				"y":       map[string]any{"type": "number", "description": "Canvas y of the drawing's 0"},
				"group":   map[string]any{"type": "boolean", "description": "Select and move as one (default true); false for separate pieces the user will rearrange"},
				"picture": noPicture,
			},
			"required": []string{"shapes"},
		},
	},
	{
		"name": "canvas_redraw",
		"description": "Move, resize, restyle or retype drawings you made with canvas_draw, in place. Only your own (\"mine\": true in " +
			"canvas_list), never the user's. Several ids change together, as one picture; a whole " +
			"drawing's id changes all of it. Returns a picture of the result and the same warnings as canvas_draw.",
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"ids":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "minItems": 1, "description": "Ids of whole drawings or of single shapes"},
				"x":         map[string]any{"type": "number", "description": "New left edge on the canvas"},
				"y":         map[string]any{"type": "number", "description": "New top edge on the canvas"},
				"w":         map[string]any{"type": "number", "description": "New width (text keeps its font size; for one text id, the width to wrap it to)"},
				"h":         map[string]any{"type": "number", "description": "New height"},
				"text":      map[string]any{"type": "string", "description": "New text or label (one shape id only)"},
				"font_size": map[string]any{"type": "number", "description": "Text and labels"},
				"color":     map[string]any{"type": "string", "enum": drawColors},
				"size":      map[string]any{"type": "string", "enum": penWidths, "description": "Pen width"},
				"fill":      map[string]any{"type": "string", "enum": fills},
				"font":      map[string]any{"type": "string", "enum": fonts},
				"picture":   noPicture,
			},
			"required": []string{"ids"},
		},
	},
	{
		"name":        "canvas_erase",
		"description": "Erase drawings you made with canvas_draw. Only your own (\"mine\": true in canvas_list), never the user's; they can undo it. Pass ids, or all: true to clear everything you drew.",
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"ids": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "minItems": 1, "description": "Ids of whole drawings or of single shapes"},
				"all": map[string]any{"type": "boolean", "description": "Erase everything you drew"},
			},
		},
	},
	{
		"name": "canvas_erase_others",
		"description": "Erase drawings you didn't make: the user's or another session's. Only when the user asked for it; they get a prompt " +
			"showing what would go, and can undo it. Pass ids from canvas_list, or a region to erase every drawing wholly inside it (the user's " +
			"pen strokes aren't in canvas_list). For your own use canvas_erase.",
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"ids": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Ids of whole drawings or of single shapes"},
				"x":   map[string]any{"type": "number", "description": "Region: left edge"},
				"y":   map[string]any{"type": "number", "description": "Region: top edge"},
				"w":   map[string]any{"type": "number", "description": "Region: width"},
				"h":   map[string]any{"type": "number", "description": "Region: height"},
			},
		},
	},
	{
		"name": "canvas_look",
		"description": "A picture of part of the canvas: drawings and arrows as they look, windows as titled outlines (canvas_read shows " +
			"what's in one). Give a region in canvas pixels (canvas_list's coordinates), or nothing for what the user sees now. theme shows it in " +
			"light or dark without changing the user's.",
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"x":     map[string]any{"type": "number", "description": "Left edge"},
				"y":     map[string]any{"type": "number", "description": "Top edge"},
				"w":     map[string]any{"type": "number", "description": "Width"},
				"h":     map[string]any{"type": "number", "description": "Height"},
				"theme": map[string]any{"type": "string", "enum": []string{"light", "dark"}, "description": "Default: the user's"},
			},
		},
	},
}

func ToolError(text string) map[string]any {
	return map[string]any{"content": []map[string]any{{"type": "text", "text": text}}, "isError": true}
}
