-- Adds the model Auto, which sends hard requests to one model and easy ones to
-- another. Say which:
--
--   plugin set router hard anthropic/claude-opus-5-5
--   plugin set router easy anthropic/claude-haiku-5-5
local settings = crush.settings { hard = "", easy = "" }
if settings.hard == "" or settings.easy == "" then return end

crush.provider("router", {
  name = "Router",
  models = { { id = "auto", name = "Auto" } },
  fallback = settings.hard,
  route = function(request)
    local prompt = ""
    for _, message in ipairs(request.messages) do
      if message.role == "user" then prompt = message.text end
    end
    -- Titles and summaries come without tools.
    if #request.tools == 0 or #prompt < 60 then return settings.easy end
  end,
})
