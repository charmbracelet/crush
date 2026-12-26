-- Shows each call of a tool as one line. Expand it, with a click for example,
-- to see all of it as usual.
local ui = crush.ui

local colors = { pending = "fg_subtle", running = "info", done = "success", failed = "error", canceled = "warning" }

-- subject returns what a call is about, in one line: its command or file, or
-- else the first text that the model passed.
local function subject(input)
  local text = input.command or input.file_path or input.pattern
  for _, value in pairs(input) do
    if type(text) ~= "string" then text = value end
  end
  if type(text) ~= "string" then return "" end
  text = text:gsub("%s*\n.*", " …")
  -- On Windows, a path can have either slash.
  local folder = (crush.cwd .. "/"):gsub("\\", "/")
  return text:sub(1, #folder):gsub("\\", "/") == folder and text:sub(#folder + 1) or text
end

ui.draw("*", function(call)
  if call.expanded then return nil end -- Crush draws it then
  return ui.row({
    ui.text("●", { fg = colors[call.status] }),
    ui.text(call.name, { bold = true }),
    ui.text(subject(call.input), { fg = "fg_more_subtle", wrap = false, grow = 1 }),
    call.seconds >= 1 and ui.text(math.floor(call.seconds) .. "s", { fg = "fg_most_subtle" }),
  }, { gap = 1 })
end, { header = false })
