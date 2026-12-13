# Changelog

What each `mima` release changes in what leaves the machine, and how it behaves.

## Unreleased

- **Usage (MIM-40, decision 0042).** While the team's owner has Usage on, `mima flush` sends, for each Claude Code
  reply, the model id and four token counts (input, output, cache read, cache creation) to `POST /api/usage`, read
  from the session's transcript and its subagents' transcripts. Only replies written after `mima` learned that Usage
  is on. No text, no tool input, no path. Usage off: nothing is read, the local notes are deleted.
