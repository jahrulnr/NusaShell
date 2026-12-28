# Organize work with projects

A project groups related conversations and the folders they should work in. Use one for a codebase, a research area, or another task that needs the same context across conversations.

![Editing a project's folders, browsing its files, and running the checks in its terminal](../assets/media/nusashell-projects.gif)

## Create a project

1. Select **+** beside **Projects** in the sidebar.
2. Give the project a name.
3. Add one or more existing folders. The first folder is the project's primary working folder.
4. Save the project.

Create a conversation from the project in the sidebar, or move an existing conversation into it from that conversation's menu. You can also ask an agent to create a project for existing folders; the agent can then start a new conversation in that project.

## Import or save a VS Code workspace

The project editor's **Add a folder** browser also shows `.code-workspace` files. Pick one to append its folders to the draft in the file's order, skipping roots already in the list. VS Code and Cursor workspace files may use `folders[].path` for a path relative to the workspace file or an absolute path, or `folders[].uri` for a local `file:` URI. Entries that cannot be used are named under **Skipped:**; a broken file or one with no usable folder does not change the draft.

When the file has a `nusashell` object, the project name, instructions, pin, memory gates, and **Local models only** values it carries fill the same draft fields. Importing does not save the project: use **Create project** or **Save** when the draft is right.

Use **Save workspace** in the project editor to write the current draft as a `.code-workspace` file that VS Code or Cursor can open. Choose a folder, edit the file name, and save. The project's folders are written in their primary-first order, relative to the workspace file when possible, and NusaShell's project fields go under the top-level `nusashell` key. Saving this file does not create or update the NusaShell project. If the file exists, NusaShell asks before replacing it; an existing `settings` object and other VS Code fields are preserved.

## Control project memory

The project editor's **Enable global memory** and **Enable project memory** switches are both on by default. Turn one off when agents in this project should not use that memory scope: global memory is shared across projects, while project memory is shared by this project's threads. Thread-only memory is unaffected.

Turning a switch off does not delete stored memories or hide them from you in **Settings → Memory**. Agents in the project cannot use that scope while it is off, including memories saved before; turning it back on makes them available again. Agents cannot change these switches themselves.

## Keep model calls on this computer

Turn on **Local models only** in the project editor and every model call that carries the project's content — its threads, files, tickets, and automations — must stay on a model on this computer. Cloud providers and models, a model a local server passes on to another server, and agents are refused there, background jobs included, and threads outside the project cannot read the project's threads. Pickers still show the other models, disabled with the reason.

Commands, web tools, the browser, MCP servers, and chat channels can still send data out, and what was sent before the switch is not recalled. When no local model is set up yet, the editor says so — add one in **Settings → Providers**, for example Ollama.

## Work across folders

The project folders become the workspace for conversations in that project. The primary folder is the working directory; additional folders provide more context to the agent and its file tools.

You can also choose a project or working directory when starting a conversation. A conversation outside a project can still use its own working directory. The folder picker has a **Browse** tab for navigating folders and a **Recent** tab for folders you picked before (up to ten, shared with the studio's output-folder picker); you can type a path directly into the path field and press Enter, and each recent row can be removed. In the thread's Workspace settings, the **Search files by meaning** box is off by default and, when on, sends the folder's text to the embedding model.

For a change requested by the owner, the resident NusaBoss thread can use `conversation_edit_project` to rename a project or replace its list of existing folders. It changes the binding, not files on disk. It can also delete a project with `conversation_delete_project`: only the project record goes, the folders on disk and the project's threads stay (the threads are released from the project), and the WebUI's Undo only covers a delete made in the WebUI.

## Manage files from the Files tab

Open the **Files** tab in a conversation's side pane to work with the files on the computer NusaShell runs on. It starts in the conversation's folder; type a path or go up to reach any other one.

- **Create**: select **New**, then **New file** or **New folder**. A new file opens for editing.
- **Upload**: select **New → Upload files…**, or drop files from your computer on the list or on a folder. Folders cannot be uploaded. A file can be up to 4 GiB.
- **Rename**: press F2, or use **Rename** in the row's **⋯** menu. Right-click opens the same menu.
- **Copy or move**: use **Copy** or **Cut**, open the other folder, and select **Paste here**. You can also drag entries onto a folder to move them, and hold Ctrl (Option on a Mac) to copy instead. **Undo** in the message after a move puts them back.
- **Select several**: Ctrl-click (Cmd-click on a Mac), Shift-click for a range, or Ctrl+A for everything. On a phone, use **Select** in the **⋯** menu, then tap the others.
- **Find**: type in **Filter this folder**. It searches names in the open folder only, not in the folders below it.
- **Edit**: open a text file and select **Edit**, then save with Ctrl+S. It works for UTF-8 text up to 1 MB. If the file changed on disk while you were editing, NusaShell asks before it overwrites anything.
- **Delete**: press Delete, or use **Delete** in the menu. The entry goes to the system trash of the computer NusaShell runs on, and you restore it there. If a place has no trash, NusaShell asks before it deletes for good. Shift+Delete skips the trash.

When a name is already taken, you choose between **Keep both**, which adds a number, and **Replace**. Replace works on files only; folders are never replaced or merged. Your home folder, NusaShell's data folder, and the folders that hold them cannot be renamed, moved, or deleted here.

Renaming or moving a folder does not change the projects and conversations that use it. Update their folder afterwards.

## Use Git in a conversation

The **Git** tab shows the repositories in your conversation's folders. If Git
is missing, the tab opens to **Install Git** or an **Installation guide** for
the machine running NusaShell. On Linux, the button needs root or
non-interactive sudo access. If NusaShell runs in a container, run the guide's
commands as root inside that container. On Windows it uses WinGet when available. On
macOS it uses Homebrew when available, or guides you through Apple's Command
Line Tools installation. After following the guide, press **Check again**.

## Keep the sidebar useful

Pin important projects or conversations, collapse project groups you are not using, and search for a conversation from the sidebar. These changes organize the conversation list without changing the underlying files.

## Correct a ticket comment

On an open ticket, use **Edit comment** to change one of your comments. Its attachments stay in place. Use **Delete comment** and confirm to remove the comment and its attachments. Comments written by threads cannot be edited or deleted here; restore an archived ticket before changing a comment.

## Manage ticket watchers

Open **Board** in a project conversation, then open a ticket. Use **Add watcher** to choose a project thread or remove a watcher from its chip. These actions do not wake threads. Assigning a ticket to a thread later will add its watch again. See [Watching and waking](../board.md#watching-and-waking).

## Related guides

- [Use an ACP agent](use-an-agent.md)
- [Provider adapters and tools](../adapters.md)
- [Conversation storage](../persistence.md)
