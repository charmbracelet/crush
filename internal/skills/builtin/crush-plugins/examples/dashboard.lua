-- A dashboard around the chat: your tests and the context in the sidebar, the
-- branch and the time in the status line.
--
-- The tests run after each turn that changed a file, and when you click on them.
--
--   plugin set dashboard test "make test"
local ui = crush.ui
local settings = crush.settings { test = "go test ./..." }

-- What the views show. They are drawn again whenever code of the plugin ran.
local tests = { seconds = {}, failed = {} }
local branch, context, changed = "", 0, false

local function run_tests()
  if tests.running then return end
  tests.running = true
  local started = os.clock()
  local result = crush.sh(settings.test, { timeout = 600 })
  tests.running, tests.ok, tests.failed = false, result.ok, {}
  table.insert(tests.seconds, os.clock() - started)
  for name in result.stdout:gmatch("%-%-%- FAIL: (%S+)") do table.insert(tests.failed, name) end
  if not result.ok and #tests.failed == 0 then
    -- Another kind of test, or none at all: the last line often says why.
    tests.failed[1] = (result.stdout .. "\n" .. result.stderr):match("([^\n]+)%s*$")
  end
end

local shown -- the session on screen
local function look()
  local session = crush.session.current()
  shown, context = session and session.id, session and session.context or 0
end
crush.on({ "start", "session_change" }, look)
-- A turn may end in a session that the user has left.
crush.on("turn_end", function(ev) if ev.session == shown then look() end end)

crush.on({ "start", "session_change", "turn_end" }, function()
  branch = crush.sh("git branch --show-current").stdout
  if changed then
    changed = false
    run_tests()
  end
end)
crush.on({ "post_tool_use:edit", "post_tool_use:write" }, function(ev) changed = changed or not ev.error end)
crush.every(10, function() end) -- for the clock

ui.panel("sidebar", {
  title = "Tests",
  on_click = run_tests,
  view = function()
    if tests.running then return ui.spinner("Running") end
    if tests.ok == nil then return ui.text("Click to run", { fg = "fg_most_subtle" }) end
    local color = tests.ok and "success" or "error"
    return {
      ui.row {
        ui.text(tests.ok and "✓ passed" or "× failed", { fg = color }),
        ui.spacer(),
        ui.text(("%.1fs"):format(tests.seconds[#tests.seconds]), { fg = "fg_most_subtle" }),
      },
      ui.list(tests.failed, { fg = "fg_more_subtle", wrap = false }),
      #tests.seconds > 1 and ui.sparkline(tests.seconds, { fg = color }),
    }
  end,
})

ui.panel("sidebar", {
  title = "Context",
  view = function()
    local color = context > 0.8 and "error" or context > 0.6 and "warning" or "primary"
    return ui.progress(context, { fg = color, label = math.floor(context * 100) .. "%" })
  end,
})

ui.panel("status", {
  align = "right",
  view = function()
    return ui.text({ branch, ui.text(os.date("  %H:%M"), { fg = "fg_most_subtle" }) }, { fg = "fg_more_subtle" })
  end,
})
