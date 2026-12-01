# dist

`build.sh` puts `AgentPing.zip` (the macOS notifier app) here, and the darwin builds of pingback embed it. The zip
isn't committed; without it pingback falls back to a plain notification with no click action.
