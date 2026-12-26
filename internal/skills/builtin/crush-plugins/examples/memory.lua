-- Gives the agent a memory for each project. Tell it to remember something, and
-- see or change what it knows with /memory.
local memory = crush.store("project") -- a table that is kept on disk
memory.facts = memory.facts or {}

crush.tool("remember", {
  description = "Keeps a fact about this project for all later sessions, such as a convention or a decision. "
    .. "Use it when the user asks you to remember something, or corrects you.",
  params = { fact = "One short sentence" },
  permission = "allow", -- it can do no harm, so it does not ask
  title = "Remember",
  summary = "{fact}",
  run = function(input)
    table.insert(memory.facts, input.fact)
    return "Kept."
  end,
})

-- The system prompt of every request gets what is known.
crush.on("request", function(ev)
  if #memory.facts == 0 then return end
  ev.system = ev.system .. "\n\nThe user had you remember this:\n- " .. table.concat(memory.facts, "\n- ")
end)

crush.command("memory", {
  description = "Change what the agent remembers",
  run = function()
    local text = crush.ui.write("Memory", {
      detail = "One fact in each line",
      value = table.concat(memory.facts, "\n"),
    })
    if not text then return end
    memory.facts = {}
    for fact in text:gmatch("[^\n]+") do table.insert(memory.facts, fact) end
  end,
})
