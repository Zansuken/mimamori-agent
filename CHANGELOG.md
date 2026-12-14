# Changelog

What each `mima` release changes in what leaves the machine, and how it behaves.

## 0.1.3 (2026-12-14)

- **Data scope (MIM-37, decision 0042).** `mima` reads the team's data scope from the server's reply to each event
  batch, caches it, and shows it in `mima status`. It sends nothing outside the scope the team's owner set.

- **Usage (MIM-40, decision 0042).** While the team's owner has Usage on, `mima flush` sends, for each Claude Code
  reply, the model id and four token counts (input, output, cache read, cache creation) to `POST /api/usage`, read
  from the session's transcript and its subagents' transcripts. Only replies written after `mima` learned that Usage
  is on. No text, no tool input, no path. Usage off: nothing is read, the local notes are deleted.
- **1-hour cache writes (MIM-42).** Each reply's usage also carries how many of its cache writes went to the 1-hour
  cache (`cacheCreation1h`), which costs more than the 5-minute one, so the estimated cost on the Stats page is right
  for Claude subscribers. Still a token count.
