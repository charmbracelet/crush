Use this tool when you need to ask the user questions during execution. This allows you to:
1. Gather user preferences or requirements
2. Clarify ambiguous instructions
3. Get decisions on implementation choices as you work
4. Offer choices to the user about what direction to take.

Usage notes:
- A "Type your own answer" option is added automatically; don't include a separate option for free form answers
- Set `multiple: true` to allow selecting more than one option
- If you recommend a specific option, make that the first option in the list and add "(Recommended)" at the end of the label

# Schema

`questions` is an array of one or more questions. Each question has:

- `question` — the complete question to ask.
- `header` — a very short label (max 30 chars) used as the tab title.
- `options` — the available choices. Each option has a `label` (display
  text, 1-5 words) and a `description` (explanation of the choice). Omit
  `options` for an open-ended question that is answered in free text.
- `multiple` — set to `true` to allow selecting more than one option.
  Defaults to a single selection.

Example:

```json
{
  "questions": [
    {
      "question": "Which database should we use?",
      "header": "Database",
      "options": [
        {"label": "PostgreSQL (Recommended)", "description": "Relational data, strong ecosystem"},
        {"label": "MongoDB", "description": "Document store, flexible schema"}
      ]
    }
  ]
}
```
