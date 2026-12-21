# Game waits for its file owner move; git over ssh checked at connect time

After a game server's user id changes, the files of the former user now all move to the new user in an init container before the game starts. A move that fails holds the game back and is retried, and a folder whose content could not all move keeps its owner so the next start can finish it. Module and theme sources cloned over git ssh now have the address checked when they connect, not only when the name is looked up. [PR #1341](https://github.com/GameplanePanel/Gameplane/pull/1341)
