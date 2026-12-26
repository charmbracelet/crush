Track multi-step work as a list the user watches live. Use it for tasks with three or more steps, covering everything the user asked for; skip it for simple ones.

- Start or replan: send `todos`, the whole list in working order. The result numbers the items.
- Finish an item: send its number in `done` as soon as it is finished, alongside your next tool calls. The next item starts by itself.
- Need the user: send `blocked` with what you need, then ask for it and end your turn.

Finish the list or set `blocked` before your final answer. If you end your turn with items open and no background work to wait for, you will be told to go on.
