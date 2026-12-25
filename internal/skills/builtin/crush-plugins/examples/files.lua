-- A file browser with a preview. Open it with /files, and press enter to attach
-- a file to your prompt.
local ui = crush.ui

-- rows shows the entries of a folder, a line each.
local function rows(entries)
  local rows = {}
  for i, entry in ipairs(entries) do
    rows[i] = ui.text(entry.name .. (entry.dir and "/" or ""), { fg = entry.dir and "info" or "fg_base", wrap = false })
  end
  return rows
end

-- short leaves out what is above the project.
local function short(dir)
  if dir:sub(1, #crush.cwd) ~= crush.cwd then return dir end
  return crush.cwd:match("[^/\\]*$") .. dir:sub(#crush.cwd + 1)
end

-- preview returns what is in a file or a folder.
local function preview(path, entry)
  if entry.dir then return ui.col(rows(crush.fs.list(path) or {})) end
  local text = crush.fs.read(path) or ""
  if text:find("\0", 1, true) then return ui.text("Not a text file", { fg = "fg_subtle" }) end
  return ui.code(text:sub(1, 20000), { lang = entry.name, line = 1 })
end

local Files = {
  width = "90%", height = "80%",
  help = { { "↑/↓", "choose" }, { "enter", "open or attach" }, { "←", "parent" } },
}
Files.__index = Files

function Files:init()
  self.filter = ui.textinput { placeholder = "Type to filter" }
  self:go(crush.cwd)
end

-- go opens a folder.
function Files:go(dir)
  local entries, err = crush.fs.list(dir)
  if not entries then return crush.notify(err, "error") end
  table.sort(entries, function(a, b)
    if a.dir ~= b.dir then return a.dir end
    return a.name:lower() < b.name:lower()
  end)
  self.title, self.dir, self.entries, self.filter.value = short(dir), dir, entries, ""
  self:choose(1)
end

-- shown returns the entries that fit the filter.
function Files:shown()
  local shown = {}
  for _, entry in ipairs(self.entries) do
    if entry.name:lower():find(self.filter.value:lower(), 1, true) then table.insert(shown, entry) end
  end
  return shown
end

function Files:choose(i)
  local shown = self:shown()
  self.selected = math.max(1, math.min(i, #shown))
  local entry = shown[self.selected]
  self.preview = nil
  if not entry then return end
  -- Reading takes a moment, in which the program goes on. By then the user may
  -- have chosen something else.
  local found = preview(self.dir .. "/" .. entry.name, entry)
  if self:shown()[self.selected] == entry then self.preview = found end
end

function Files:update(msg)
  local entry = self:shown()[self.selected]
  if msg.key == "up" or msg.action == "wheel_up" then
    self:choose(self.selected - 1)
  elseif msg.key == "down" or msg.action == "wheel_down" then
    self:choose(self.selected + 1)
  elseif msg.key == "enter" and entry then
    local path = self.dir .. "/" .. entry.name
    if entry.dir then self:go(path) else self:quit(path) end
  elseif self.filter:update(msg) then
    self:choose(1)
  elseif msg.key == "left" or msg.key == "backspace" then
    self:go(self.dir:match("^(.+)[/\\][^/\\]+$") or "/") -- the filter is empty
  end
end

function Files:view()
  return ui.col({
    self.filter,
    ui.row({
      ui.list(rows(self:shown()), { bullet = "", selected = self.selected, width = "30%" }),
      ui.col({ self.preview }, { grow = 1 }),
    }, { gap = 2, grow = 1 }),
  }, { gap = 1 })
end

crush.command("files", {
  description = "Browse files and attach one",
  run = function()
    local path = ui.run(setmetatable({}, Files))
    if path then crush.editor.attach(path) end
  end,
})
