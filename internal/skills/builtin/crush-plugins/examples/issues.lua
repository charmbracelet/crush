-- Type # in the input to pick one of the project's open issues. In replies, #123
-- becomes a link. This needs GitHub's gh command.
local repo

crush.on("start", function()
  local result = crush.sh("gh repo view --json url --jq .url")
  if result.ok then repo = result.stdout end
end)

crush.editor.complete("#", function()
  local result = crush.sh("gh issue list --limit 200 --json number,title")
  local items = {}
  for _, issue in ipairs(result.ok and crush.json.decode(result.stdout) or {}) do
    items[#items + 1] = { label = "#" .. issue.number, detail = issue.title }
  end
  return items
end)

crush.ui.rewrite("assistant", function(text)
  if not repo then return end
  local code -- the backticks that began it. In code, #333 may be a color.
  return (text:gsub("(`*)([^`]*)", function(ticks, rest)
    if ticks ~= "" and not code then
      code = ticks
    elseif ticks == code then
      code = nil
    end
    return not code and ticks .. rest:gsub("#(%d+)", "[#%1](" .. repo .. "/issues/%1)") or nil
  end))
end)
