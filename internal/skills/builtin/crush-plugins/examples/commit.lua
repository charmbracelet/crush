-- /commit has the small model write a message for what is staged, lets you edit
-- it, commits, and leaves a card in the chat.
local ui = crush.ui

local function commit()
  local staged = crush.sh("git diff --cached")
  if staged.stdout == "" then
    return crush.notify(staged.ok and "Nothing is staged." or staged.stderr, "warn")
  end

  local message, err = ui.spin("Reading the changes", function()
    return crush.llm("Write the commit message for this change:\n\n" .. staged.stdout:sub(1, 60000), {
      system = "Reply with the commit message only: a subject under 72 characters in the imperative "
        .. "and, only if the change needs explaining, a blank line and a short body.",
    })
  end)
  if not message then
    return err ~= "canceled" and crush.notify(err, "error")
  end

  message = ui.write("Commit", {
    value = message,
    validate = function(text)
      if not text:find("%S") then return "Say what changed." end
    end,
  })
  if not message then return end

  -- Values go in as variables, so there is nothing to quote.
  local result = crush.sh('git commit -m "$message" && git log -1 --format=%h', { env = { message = message } })
  if not result.ok then return crush.notify(result.stderr, "error") end
  local subject = message:match("[^\n]+")
  crush.chat.add("commit", { hash = result.stdout:match("%x+$"), subject = subject }, {
    tell = "The user committed what was staged: " .. subject,
  })
end

crush.command("commit", { description = "Commit what is staged", run = commit })

crush.chat.card("commit", function(data)
  return ui.row { ui.badge(data.hash, { bg = "success" }), data.subject, gap = 1 }
end)
