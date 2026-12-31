Track multi-step work in a list the user watches live. Use it for three or more steps, and cover everything the user asked for.

- Start or replan: send `todos`, the whole list in order. The result numbers the items.
- Finish an item: send its number right away, as in {"done": [2]}, alongside your next tool calls. The next item starts by itself.
- Need the user: send `blocked` with what you need, ask for it, and end your turn.

Before your final answer, finish the list or set `blocked`. Otherwise you will be told to go on, unless background work is still running.
