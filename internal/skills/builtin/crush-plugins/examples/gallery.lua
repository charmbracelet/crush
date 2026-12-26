-- Every element of crush.ui on a few pages. Open it with /gallery.
local ui = crush.ui

-- example puts a heading above what it shows.
local function example(name, ...)
  return ui.col { ui.rule(name), ... }
end

local function text()
  local styles = {}
  for i, style in ipairs { "bold", "italic", "underline", "strike", "faint", "reverse" } do
    styles[i] = ui.text(style, { [style] = true })
  end
  table.insert(styles, ui.text("link", { link = "https://charm.land", fg = "info" }))

  -- A color is one of the theme's, hex, a number from 0 to 255 or a name.
  local colors = {}
  for i, color in ipairs { "primary", "secondary", "accent", "success", "warning", "error", "info", "fg_subtle", "#ff8800", 212, "Malibu" } do
    colors[i] = ui.text(color, { fg = color })
  end

  local path = "~/work/crush/internal/ui/nodes/testdata/TestElements/a-table-with-a-rather-long-name-that-goes-on-and-on-and-on.golden"
  return ui.col {
    example("Styles", ui.row(styles, { gap = 2, wrap = true })),
    example("Colors", ui.row(colors, { gap = 2, wrap = true })),
    example("A paragraph", ui.text {
      "Texts in a text flow as one paragraph: built in ",
      ui.text("3.2s", { bold = true, fg = "success" }),
      " with ",
      ui.text("2 warnings", { fg = "warning" }),
      ", see ",
      ui.text("the log", { underline = true }),
      ". What does not fit goes on in the next line, 漢字も大丈夫.",
    }),
    example("Too long for a line",
      ui.text(path, { wrap = false }),
      ui.text(path, { wrap = "start" }),
      ui.text(path, { wrap = "middle" })),
    example("Alignment",
      ui.text "start",
      ui.text("center", { align = "center" }),
      ui.text("end", { align = "end" })),
    example("The output of a program", ui.text("\27[32m✓\27[m 12 passed  \27[31m✗\27[m 1 failed  \27[2m(0.4s)\27[m", { ansi = true })),
    gap = 1,
  }
end

local function layout()
  local function block(label, options)
    options = options or {}
    options.bg, options.pad = options.bg or "bg_less_visible", { 0, 1 }
    return ui.text(label, options)
  end
  return ui.col {
    example("grow shares what is left", ui.row {
      block("width = 13", { width = 13 }),
      block("grow = 1", { grow = 1, bg = "primary", fg = "on_primary" }),
      block("grow = 2", { grow = 2, bg = "bg_most_visible" }),
      gap = 1,
    }),
    example("Percentages", ui.row {
      block("30%", { width = "30%" }),
      block("70%", { width = "70%", bg = "bg_most_visible" }),
    }),
    example("justify",
      ui.row { "start", "a", "b", gap = 1 },
      ui.row { "center", "a", "b", gap = 1, justify = "center" },
      ui.row { "end", "a", "b", gap = 1, justify = "end" },
      ui.row { "between", "a", "b", justify = "between" }),
    example("A spacer pushes the rest away", ui.row {
      ui.text("Deploys", { bold = true }),
      ui.spacer(),
      ui.text("3 running", { fg = "fg_subtle" }),
    }),
    example("Neighbors are as high as the highest", ui.row {
      block("three\nlines\nhigh", { bg = "primary", fg = "on_primary" }),
      block("stretched"),
      ui.col { block("in the center"), justify = "center" },
      ui.col { block("at the end"), justify = "end" },
      gap = 1,
    }),
    example("wrap goes on in a new line", ui.row {
      ui.badge "one", ui.badge("two", { bg = "success" }), ui.badge("three", { bg = "warning" }),
      ui.badge("four", { bg = "info" }), ui.badge("five", { bg = "error" }), ui.badge("six", { bg = "secondary" }),
      gap = 1, wrap = true,
    }),
    gap = 1,
  }
end

local function boxes()
  local borders = {}
  for i, border in ipairs { "rounded", "normal", "thick", "double", "block", "hidden" } do
    borders[i] = ui.box({ border }, { border = border, width = 14 })
  end
  return ui.col {
    ui.box({ "A box is a col with a border.", "Its title and footer sit in that." }, { title = "Deploys", footer = "3 of 10" }),
    ui.box({ "It can look any way you like." }, {
      title = { "Deploys ", ui.text("live", { fg = "success" }) }, title_align = "center",
      border = "double", border_fg = "primary", bg = "bg_least_visible", pad = { 1, 3 },
    }),
    ui.row(borders, { gap = 1, wrap = true }),
    ui.row {
      ui.box({ "Boxes in a row", "are as high as", "the highest." }, { grow = 1, title = "One" }),
      ui.box({ "And as wide as", "they grow." }, { grow = 1, title = "Two", border_fg = "secondary" }),
      gap = 1,
    },
    ui.box { ui.box { ui.box { "In each other" } } },
    gap = 1,
  }
end

local function lists()
  local services = {
    { "api", ui.text("running", { fg = "success" }), "12 MB", "3m" },
    { "web-frontend", ui.text("failed", { fg = "error" }), "1.2 GB", "10m" },
    { "worker", ui.text("starting", { fg = "warning" }), "340 kB", "8s" },
  }
  local columns = { "Name", "Status", { "Size", align = "end" }, { "Age", align = "end" } }
  return ui.col {
    example("A table", ui.table(services, { columns = columns })),
    example("With a selected row", ui.table(services, { columns = columns, selected = 2 })),
    example("With a border", ui.table(services, { columns = columns, border = "rounded" })),
    ui.row {
      example("A list", ui.list {
        "Plan the work",
        "Work the plan, which takes long enough to need a second line",
        ui.list { "with", "care" },
        "Ship it",
      }),
      example("Numbered", ui.list({ "Build", "Test", "Deploy" }, { bullet = "1.", selected = 2 })),
      gap = 3,
    },
    example("Keys", ui.keys { { "enter", "open" }, { "ctrl+r", "reload" }, { "tab", "next page" }, { "esc", "close" } }),
    gap = 1,
  }
end

local function charts()
  local wave = {}
  for i = 1, 60 do wave[i] = math.sin(i / 5) * 40 + 50 end
  return ui.col {
    example("Progress",
      ui.progress(0.3),
      ui.progress(0.65, { gradient = true, label = "65%" }),
      ui.row { "Uploading", ui.progress(0.875, { gradient = { "warning", "success" } }), "7/8", gap = 1 }),
    example("Sparklines",
      ui.sparkline(wave),
      ui.sparkline(wave, { height = 3, fg = "success", margin = { 1, 0, 0, 0 } })),
    example("Spinners turn by themselves", ui.row { ui.spinner "Working", ui.spinner { size = 15 }, gap = 4 }),
    example("Badges", ui.row {
      ui.badge "NEW", ui.badge("OKAY!", { bg = "success" }), ui.badge("WARNING", { bg = "warning" }), ui.badge("ERROR", { bg = "error" }),
      gap = 1,
    }),
    example("Gradients",
      ui.gradient "Charm makes the command line glamorous",
      ui.gradient("From warning to error", { from = "warning", to = "error", bold = true })),
    gap = 1,
  }
end

local function code()
  local old = 'func greet(name string) {\n\tfmt.Println("Hello", name)\n}\n'
  local new = 'func greet(name string) {\n\tif name == "" {\n\t\tname = "world"\n\t}\n\tfmt.Println("Hello", name)\n}\n'
  return ui.col {
    example("Markdown", ui.markdown [[
# Release notes

Crush has **plugins** in `Lua` now. See [the docs](https://charm.land).

1. Drop in a file
2. That is all
]]),
    example("Code", ui.code(new, { lang = "go", line = 41 })),
    example("A diff", ui.diff { old = old, new = new, path = "greet.go" }),
    example("Side by side", ui.diff { old = old, new = new, path = "greet.go", layout = "split" }),
    gap = 1,
  }
end

-- crush.ui.image shows a picture from a file the same way.
local function pictures()
  -- Pixels are rows of colors, and false lets the background through.
  local palette, heart = { r = "error", w = "#ffffff" }, {}
  for y, row in ipairs { " rr   rr ", "rrrr rrrr", "rwrrrrrrr", "rrrrrrrrr", " rrrrrrr ", "  rrrrr  ", "   rrr   ", "    r    " } do
    heart[y] = {}
    for x = 1, #row do heart[y][x] = palette[row:sub(x, x)] or false end
  end
  local plasma = {}
  for y = 1, 16 do
    plasma[y] = {}
    for x = 1, 48 do
      local v = math.sin(x / 6) + math.sin(y / 4) + math.sin((x + y) / 8)
      plasma[y][x] = ("#%02x%02x%02x"):format(107 + v * 40, 80 + v * 20, 255 - math.abs(v) * 40)
    end
  end
  return ui.col {
    example("Pixels", ui.row { ui.pixels(heart), ui.pixels(plasma), gap = 3 }),
    gap = 1,
  }
end

local pages = {
  { "Text", text },
  { "Layout", layout },
  { "Boxes", boxes },
  { "Lists", lists },
  { "Charts", charts },
  { "Code", code },
  { "Pictures", pictures },
}

local Gallery = { title = "Gallery", where = "full", page = 1 }
Gallery.__index = Gallery

function Gallery:update(msg)
  if msg.key == "right" or msg.key == "tab" then
    self.page = self.page % #pages + 1
  elseif msg.key == "left" or msg.key == "shift+tab" then
    self.page = (self.page - 2) % #pages + 1
  elseif msg.key == "q" then
    self:quit()
  end
end

function Gallery:view()
  local tabs = {}
  for i, page in ipairs(pages) do
    tabs[i] = i == self.page and ui.badge(page[1]) or ui.text(page[1], { fg = "fg_more_subtle", pad = { 0, 1 } })
  end
  return ui.col {
    ui.row(tabs),
    ui.col({ pages[self.page][2]() }, { grow = 1 }),
    ui.keys { { "←/→", "page" }, { "q", "close" } },
    gap = 1, pad = { 1, 2 },
  }
end

crush.command("gallery", {
  description = "Show every element of crush.ui",
  run = function() crush.ui.run(setmetatable({}, Gallery)) end,
})
