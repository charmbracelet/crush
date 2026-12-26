-- Snake. Play it with /snake.
local ui = crush.ui

local WIDTH, HEIGHT = 24, 14
local UP, DOWN, LEFT, RIGHT = { 0, -1 }, { 0, 1 }, { -1, 0 }, { 1, 0 }
local KEYS = {
  up = UP, w = UP, k = UP, down = DOWN, s = DOWN, j = DOWN,
  left = LEFT, a = LEFT, h = LEFT, right = RIGHT, d = RIGHT, l = RIGHT,
}

local Snake = {
  title = "Snake",
  width = WIDTH * 2, -- a cell of the terminal is half as wide as it is tall
  height = HEIGHT + 2,
  help = { { "arrows", "steer" }, { "space", "pause" } },
}
Snake.__index = Snake

-- init runs when the program starts, and update calls it for another round.
function Snake:init()
  self.saved = crush.store() -- kept on disk
  self.body = { { 8, 7 }, { 7, 7 }, { 6, 7 } } -- from head to tail
  self.heading, self.turns = RIGHT, {}
  self.score, self.over, self.paused = 0, false, false
  self.tick = 0.13
  self:place_apple()
end

function Snake:is_on(x, y)
  for _, part in ipairs(self.body) do
    if part[1] == x and part[2] == y then return true end
  end
end

function Snake:place_apple()
  repeat
    self.apple = { math.random(WIDTH), math.random(HEIGHT) }
  until not self:is_on(self.apple[1], self.apple[2])
end

function Snake:move()
  self.heading = table.remove(self.turns, 1) or self.heading
  local x, y = self.body[1][1] + self.heading[1], self.body[1][2] + self.heading[2]
  if x < 1 or x > WIDTH or y < 1 or y > HEIGHT or self:is_on(x, y) then
    self.over, self.tick = true, nil -- no more ticks
    self.saved.best = math.max(self.saved.best or 0, self.score)
    return
  end
  table.insert(self.body, 1, { x, y })
  if x == self.apple[1] and y == self.apple[2] then
    self.score = self.score + 1
    self.tick = math.max(0.05, self.tick * 0.97) -- a little faster each time
    self:place_apple()
  else
    table.remove(self.body)
  end
end

function Snake:update(msg)
  local turn = KEYS[msg.key]
  if msg.type == "tick" and not self.paused then
    self:move()
  elseif msg.type == "focus" and not msg.focused then
    self.paused = true -- something else needs the user
  elseif msg.key == "space" and self.over then
    self:init()
  elseif msg.key == "space" then
    self.paused = not self.paused
  elseif turn then
    self.paused = false
    -- Turns wait in line, so that two quick ones both count.
    local last = self.turns[#self.turns] or self.heading
    if #self.turns < 3 and (turn[1] == 0) ~= (last[1] == 0) then table.insert(self.turns, turn) end
  end
end

function Snake:view()
  local cells = { [self.apple[2] * 100 + self.apple[1]] = "apple" }
  for i, part in ipairs(self.body) do
    cells[part[2] * 100 + part[1]] = i == 1 and "head" or "body"
  end

  local board = {}
  for y = 1, HEIGHT do
    local row = {}
    for x = 1, WIDTH do
      local cell = cells[y * 100 + x]
      if cell == "head" then
        row[x] = ui.text("••", { fg = "bg_base", bg = self.over and "error" or "secondary" })
      elseif cell == "body" then
        row[x] = ui.text("  ", { bg = "primary" })
      elseif cell == "apple" then
        row[x] = ui.text("▐▌", { fg = "success", bg = "bg_least_visible" })
      else
        row[x] = ui.text("  ", { bg = "bg_least_visible" })
      end
    end
    board[y] = ui.row(row)
  end

  local note = self.over and "Game over. Space for another round."
    or self.paused and "Paused. Space to go on."
    or "Best " .. (self.saved.best or 0)
  return { ui.col(board), "", ui.row { "Score " .. self.score .. "  ", ui.text(note, { fg = "fg_subtle" }) } }
end

crush.command("snake", {
  description = "Play a round of snake",
  run = function() crush.ui.run(setmetatable({}, Snake)) end,
})
