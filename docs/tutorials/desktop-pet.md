# Keep a pet on the desktop

The desktop pet is a small companion that stays on top of your other
windows. It shows when your threads are working, and a click on it opens a
chat without bringing up the whole app.

It is part of NusaShell Desktop, on Windows, macOS, and Linux with an X11
session. A browser tab has no pet, and Wayland sessions are not supported
yet. The macOS version has not been tested on a real Mac.

## Turn it on

Open **Settings → Desktop pet** and switch on **Show the pet**, or tick
**Show pet** in the tray menu. The pet appears at the bottom right of the
screen.

While the pet is out, closing the NusaShell window leaves the pet running.
To close the app completely, choose **Quit** in the tray menu.

## Use it

- **Click** the pet to open or close the chat beside it. If its bubble says
  a thread is working or has finished, the chat opens that thread.
- **Double-click** it to open the full window.
- **Drag** it anywhere. It remembers the place.
- **Right-click** it to open NusaShell, open the pet's settings, or hide it.

Clicks beside the pet go to whatever is behind it.

| The pet | Means |
| --- | --- |
| Looks around | No thread is working |
| Thinks | At least one thread is working |
| Waves, "Done" | A thread finished |
| Slumps, "Needs attention" | A thread failed or was stopped |

Scheduled automations do not move the pet.

## Use another pet

If you have custom pets in ChatGPT desktop, they are listed on the same
settings page under **From ChatGPT desktop**. Press **Import**, then
**Use**. NusaShell keeps its own copy, so the pet stays even if you remove
it from ChatGPT.

Pets made with sprite version 2 or 3 work. A version 1 pet is listed but
cannot be imported; it has to be made again as a newer version.

## Make your own pet

Ask in a thread, for example: "Use `hatch-pet` to make a pet of a sleepy
orange cat", and attach a picture if you have one. The agent draws the pet,
checks it with you, and adds it to **Settings → Desktop pet**, where you
press **Use**.

Before you start, open the Image tab of **Settings → Models** and choose an
image model that has a **Background** option, set to **Transparent**, and
that accepts reference images. Set it back afterwards if you do not want
every image without a background.

A pet takes at least five images, plus one for each pose that has to be
redrawn, billed to that model.
