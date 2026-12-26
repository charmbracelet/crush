-- Harbor, a calm blue look for Crush, with a boat on the start screen. Pick the
-- theme under "Themes" in the commands (ctrl+p).
local ui = crush.ui

crush.theme.add("harbor", {
  base = "charmtone-panther", -- for what is left out here

  primary = "#5fa8d3",
  secondary = "#f4a259",
  accent = "#62d2a2",
  keyword = "#cba6f7",
  on_primary = "#0f1a24",

  bg_base = "#0f1a24",
  bg_least_visible = "#152430",
  bg_less_visible = "#1d3040",
  bg_most_visible = "#2b4457",
  separator = "#1d3040",

  fg_base = "#d8e2ea",
  fg_subtle = "#a9bccb",
  fg_more_subtle = "#7d93a5",
  fg_most_subtle = "#587086",
})

ui.placeholder { ready = { "Where to?", "All hands on deck" }, working = { "Under sail" } }
ui.working {
  frames = { "▁▂▃", "▂▃▄", "▃▄▃", "▄▃▂", "▃▂▁", "▂▁▂" },
  interval = 0.2,
  text = function(seconds) return "Under sail for " .. seconds .. "s" end,
}

-- One letter is a pixel, and two rows of them are a line.
local colors = { s = "#d8e2ea", r = "#f4a259", h = "#a05a2c", w = "#2f6f9f", l = "#5fa8d3" }
local boat = {
  "         r              ",
  "        rr              ",
  "        srs             ",
  "       ssrss            ",
  "      sssrsss           ",
  "     ssssrssss          ",
  "    sssssrsssss         ",
  "         r              ",
  "   hhhhhhhhhhhhhh       ",
  "    hhhhhhhhhhhh        ",
  "wwwlwwwwwlwwwwwwwlwwwwlw",
  "wlwwwwwlwwwwlwwwwwwwlwww",
}
local pixels = {}
for y, row in ipairs(boat) do
  pixels[y] = {}
  for x = 1, #row do pixels[y][x] = colors[row:sub(x, x)] or false end
end

ui.hide("landing.logo")
ui.panel("landing", function()
  return ui.row({
    ui.pixels(pixels),
    ui.col({ ui.gradient("Harbor", { bold = true }), ui.text("Fair winds.", { fg = "fg_subtle" }) }, { justify = "center" }),
  }, { gap = 3 })
end)
