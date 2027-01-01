Run and control a command in a real terminal shown in Crush's UI. Use it only when a command needs a terminal: it prompts for input (logins, passwords, confirmations) or opens a full-screen UI. Commands that do not need a terminal belong in bash, which is faster and opens no dialog. One session exists at a time.

<keyboard>
Either you or the user holds the keyboard.
- start (default): the user holds it. The call blocks until the command exits, the user hands it back or closes the terminal, or 5 minutes pass. It returns the transcript, or the screen if they handed it to you.
- start with wait: false: you hold it and drive with write/read. The user watches but cannot type.
- handover: give the user the keyboard for what only they can do (passwords, 2FA, choices that are theirs). Say what to do in description. It blocks like a waiting start.
- take: ask for the keyboard of a terminal the user holds, including one they opened. The user approves it.
- The user can press ctrl+t in the panel to swap the keyboard, or ctrl+q to kill the session. Re-read before assuming state.

You can only write, paste, or kill while you hold the keyboard. When a waiting start or handover reports the session is still running, the user is likely still working: wait with { "action": "read", "wait_seconds": 300 } rather than taking the keyboard. Never ask for a secret in chat; hand over instead.
</keyboard>

<permissions>
Each write and paste asks the user for permission, since a shell runs whatever you type. Exception: once the user approves a navigation-only write (arrows, home/end, pageup/pagedown, tab, shift+tab, esc, wheel scrolling) in a terminal, later navigation-only writes there skip the prompt. Keep navigation in writes of its own. Text, enter, and clicks always ask. The block list applies to written and pasted text, except in sysadmin mode.
</permissions>

<input>
- Use named keys, not raw escape sequences; they are encoded for the mode the program enabled. Examples: "enter", "up", "pagedown", "shift+tab", "ctrl+c", "f5", "alt+enter".
- Use paste for multi-line text so it is inserted, not run line by line.
- Mouse coordinates are 1-based and match the cursor position read reports. Programs without mouse tracking ignore mouse events, but full-screen ones get the wheel as arrow keys.
- Each write returns the redrawn screen. Drive TUIs in small steps and follow the key hints on screen.
- To wait for a prompt, read with wait_for instead of polling or guessing settle_ms.
</input>

<examples>
- User writes a commit message: { "action": "start", "command": "git commit", "description": "Write commit message" }
- Drive a prompt: { "action": "start", "command": "gh auth login", "wait": false } then { "action": "write", "text": "y", "keys": ["enter"] }
- Wait for a prompt: { "action": "read", "wait_for": "Password:", "wait_seconds": 60 }
- Let the user type a password: { "action": "handover", "description": "Enter your SSH password" }
- Drive a terminal the user opened: { "action": "take" }
</examples>
