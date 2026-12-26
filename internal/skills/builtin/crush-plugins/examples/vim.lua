-- Vim keys for the prompt: esc for normal mode, i to go back to typing.
-- Normal mode has h j k l w b e 0 $ i a A o x dd p. Keys that are not
-- letters, such as enter and ctrl+p, do what they always do.
local editor, ui = crush.editor, crush.ui
local END = math.huge -- the editor stops at the end of a line by itself

local mode = "insert"
local pending = ""  -- the first d of dd
local register = "" -- what x and dd took, for p

editor.prompt(function()
  if mode == "normal" then
    return ui.text(" N ", { bg = "primary", fg = "on_primary", bold = true })
  end
end)

local function switch(to)
  mode = to
  editor.cursor_style(to == "insert" and "bar" or "block")
end

local function move(lines, columns)
  local at = editor.cursor()
  editor.set_cursor(at.line + lines, at.column + columns)
end

-- The text, and the cursor's place in it as one number.
local function read()
  local text, at, start = editor.text(), editor.cursor(), 1
  for _ = 2, at.line do start = text:find("\n", start, true) + 1 end
  return text, start + at.column - 1
end

local function go(text, place)
  local before = text:sub(1, place - 1)
  local _, breaks = before:gsub("\n", "")
  editor.set_cursor(breaks + 1, #before:match("[^\n]*$") + 1)
end

local commands = {
  h = function() move(0, -1) end,
  l = function() move(0, 1) end,
  j = function() move(1, 0) end,
  k = function() move(-1, 0) end,
  ["0"] = function() move(0, -END) end,
  ["$"] = function() move(0, END) end,
  w = function()
    local text, place = read()
    go(text, text:match("^%S*%s+()", place) or #text + 1)
  end,
  e = function()
    local text, place = read()
    go(text, (text:match("^.%s*%S+()", place) or #text + 1) - 1)
  end,
  b = function()
    local text, place = read()
    go(text, text:sub(1, place - 1):match("()%S+%s*$") or 1)
  end,

  i = function() switch("insert") end,
  a = function() move(0, 1) switch("insert") end,
  A = function() move(0, END) switch("insert") end,
  o = function() move(0, END) editor.insert("\n") switch("insert") end,

  x = function()
    local text, place = read()
    -- A character may have several bytes.
    local char = text:match("^[^\n][\128-\191]*", place)
    if char then
      register = char
      editor.set(text:sub(1, place - 1) .. text:sub(place + #char))
      go(text, place)
    end
  end,
  dd = function()
    local line, lines = editor.cursor().line, {}
    for text in string.gmatch(editor.text() .. "\n", "([^\n]*)\n") do lines[#lines + 1] = text end
    register = "\n" .. table.remove(lines, line)
    editor.set(table.concat(lines, "\n"))
    editor.set_cursor(line, 1)
  end,
  p = function()
    move(0, register:sub(1, 1) == "\n" and END or 1)
    editor.insert(register)
  end,
}

editor.on_key(function(key, text)
  if mode == "insert" then
    if key ~= "esc" then return false end
    move(0, -1)
    switch("normal")
    return true
  end
  local command = commands[pending .. key]
  pending = not command and key == "d" and "d" or ""
  if command then
    command()
    return true
  end
  if key == "enter" then switch("insert") end
  return text ~= "" -- letters without a meaning are not typed
end)

switch("insert")
