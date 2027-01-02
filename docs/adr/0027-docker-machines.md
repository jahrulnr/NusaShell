# ADR-0027: Threads can work inside a Docker container NusaShell keeps

## Status

**Accepted — 2027-01-02.** In force for `application/docker`,
`infrastructure/service/docker`, `/api/docker`, Settings → Docker machines, and
the `docker` environment of a thread. Extends ADR-0001 with a third environment.

Left for later: copying a project into a container, channels on a container, and
switching tools on and off per thread.

## Context

A model on the owner's computer works with the owner's rights. A careless one
can delete a home folder. The owner wants a place where a model can install,
break, and test things, without giving up the tools it has today.

Threads on SSH machines already work that way: the model, memory, and the
conversation stay in NusaShell, and the file tools and commands run elsewhere.
A container is the same idea with a machine NusaShell can make itself.

## Decision

### 1. The Docker that is there, and only our own things in it

NusaShell ships no Docker. It uses the one the owner has, or installs one on
their click (§6). Settings has a choice of which Docker to use, because regular
and rootless Docker can sit side by side on Linux. A container remembers the
Docker it was made in and keeps using it.

Dockers on other computers are saved as **hosts**, and a template names the one
it is built on and its containers run on. The choice sits on the template,
because an image belongs to one Docker and one kind of processor. A host is
reached in one of two ways:

- Through an SSH machine of NusaShell's. That reuses its sign-in, its checked
  host key, and its one connection, and opens Docker's socket over it. The
  `docker` command knows none of that, so a build reaches the host through a
  port on loopback that only it can use: both ends need a certificate made for
  that one command.
- At an address. Certificates are named by their folder and never copied. An
  address without them is used with a warning, not refused: what the owner's
  network protects is theirs to judge.

Swarm and Kubernetes are not hosts. A Swarm manager answers as an ordinary
Docker. Kubernetes builds no images and starts no single containers, so it would
be an engine of its own behind the same port (`DockerEngine`), not an address.

Everything NusaShell makes carries the label `com.nusashell.managed`, a name
starting with `nusashell-`, and an id from NusaShell's own database. Lists,
stop, delete, and cleanup go by that id. The owner's own containers, images, and
volumes are never listed and never touched.

### 2. Templates and containers

- A **template** is a Dockerfile or an image name, plus limits, internet on or
  off, a setup command, variables, and secrets. NusaShell keeps the Dockerfile as
  text; it can be edited, exported, and imported.
- A **container** is made from a template when a thread first works in it. It
  keeps a copy of the settings it was made with, so editing a template changes
  new containers only. A thread can also join a container that exists.
- The container has one volume at its working folder. Everything else is the
  container's own layer.

A save keeps the text first and builds second. A failed build keeps the image
before it, and says so. The build has no context folder: a `COPY` from the
computer cannot work and the error says that in those words.

### 3. What a container cannot do

- No folder of the computer is mounted, no `docker.sock`, no privileged mode, no
  extra capabilities. What would make root inside a container dangerous is what
  is handed to it, so nothing is.
- Built-in templates run as root, because `apt install` and `apk add` have to
  work. An image of the owner's own keeps its `USER`.
- Containers sit on a network of their own where they cannot reach each other,
  or on none when the template has internet off.
- Ports open on `127.0.0.1` only, one at a time, on the owner's click.
- Git credentials and secrets of NusaShell are not copied in. A template's own
  secrets are given to commands as variables and never written into the image,
  the container's settings, or an export.

**The NusaShell API.** With no owner password it admits every local process. A
container on regular or rootless Docker on Linux cannot reach the computer's
loopback. On Docker Desktop and similar, `host.docker.internal` does. There, a
container with internet on needs an owner password, the same rule as ADR-0019 §5.

### 4. Tools

File tools, search, commands, sessions, and project context work in the
container. Web search and fetch, memory, the board, messages to other threads,
plans, skills, and media stay as they are. MCP servers, plugins with programs,
the browser, and computer use are neither offered nor run, because they act on
the computer. The list is fixed and closed: a tool nobody put on it is refused.

Agents over ACP and fusions that use one do not run in a container, as on SSH.

A project can hold threads on the computer and threads in containers. They
message each other and share the project's instructions and board. They do not
see each other's files.

Notes a thread in a container makes are kept as shared, never as facts about a
machine: the container is going to be deleted.

### 5. A container's life

It starts on the first call that needs it and stops after 30 minutes without
one (the template can say two hours or never). Running commands, open terminals,
and open ports keep it up. Files stay when it stops; only the owner deletes it,
after a warning that names the threads in it. Everything running in it ends when
NusaShell stops.

### 6. Setup

A missing Docker is installed on one click. The guide with commands and official
links is the fallback, and it is always there to read.

| Computer | What the click does |
|---|---|
| Ubuntu, Debian and their relatives | Docker's own repository, set up rootless; a release it has no packages for gets the distribution's Docker, regular, with the `docker` group |
| Fedora, RHEL and their relatives | Docker's own repository, set up rootless |
| openSUSE | the distribution's Docker, set up rootless |
| Arch, Alpine | the distribution's Docker, regular, with the `docker` group |
| Windows | WSL 2 when it is missing, then Docker Desktop for this user |
| macOS | Docker Desktop |

The distributions' own package on Ubuntu and Debian leaves out the tools that
set Docker up rootless, which is why Docker's repository comes first there.

Rootless is first on Linux because the `docker` group is root on the computer: a
model in an ordinary thread could use it to read any file. An existing regular
Docker stays usable, and the page says what the group means. NusaShell never
replaces or removes a Docker that is there.

Administrator rights come from root, from a `sudo` that needs no password, or
from the system's own password window (polkit, UAC). NusaShell never sees the
password. On macOS nothing needs them: the app is copied into Applications, and
Docker Desktop asks for its terms in its own window. Where none of these exists, the page shows the
commands. What needs a restart or a new sign-in is said before the click, and
setup goes on by itself afterwards. On Windows, Docker Desktop's terms are shown with
their link and accepted by the owner in the dialog; without that the click does
nothing.

"Installed" is not "usable", so the page tells these apart: not installed;
installed and not running; running, but this user has no access; access given,
but not yet picked up by the running NusaShell (sign out, or restart where
NusaShell runs without a sign-in); Docker switched to Windows containers; and
NusaShell itself running in a container.

### 7. Registries

A registry is a place images come from: Docker Hub, GHCR, Harbor, one's own.
Signing in is `docker login`, and Docker keeps the sign-in where it keeps all of
them. NusaShell passes the password on and stores nothing.

### 8. How NusaShell talks to Docker

The Docker Engine API for containers, commands, and files, over the local socket
or `docker system dial-stdio` where there is none to open. The `docker` command
for building, pulling, and signing in, because BuildKit and credential helpers
live there. No new Go dependency.

Files are read through the archive API and written through a command as the
container's own user, so a new file belongs to whoever the container runs as.

## What happens when

| Case | What NusaShell does |
|---|---|
| Docker stops in the middle of a command | The call ends with "the connection to Docker was lost". The next call says Docker is not running. |
| NusaShell restarts in the middle of a command | Leftover containers it had running are stopped, and the session is reported as cut, as for any session. |
| A container was deleted outside NusaShell | It is made again from the same image with the same files, since the volume is separate. The thread is told that installed programs are gone. |
| The volume was deleted too | Made again empty, and the thread is told. |
| The image was deleted outside NusaShell | A container that exists goes on. A new one asks for a build. |
| Two threads in one container | Allowed and shown. Each has its own sessions; files are shared, like two threads in one folder. |
| The 4-minute limit, or Stop | The command's process group is killed inside the container. When that cannot be confirmed, the result says so. |
| Memory limit reached | The command ends with the reason, not with a bare exit 137. |
| Attachments and media | They stay on the computer and are readable by the file tools at their own path, as on SSH. A command in the container does not see them. |
| File ownership and line endings | New files belong to the container's user. Contents are never converted. |
| The image is for another processor | The build or pull goes through with Docker's warning; a start that fails with `exec format error` is explained. |
| Windows containers mode | Not supported. The page says how to switch. |
| Docker on another computer | Works, and the page, the thread's menu, and its header name the host. Opened ports still land on this computer. |
| A host is off or slow | It is asked once and then left alone for five seconds. Lists wait two seconds for it, show its containers as they were last seen, and are corrected when it answers. Other hosts are not held up. |
| A host is removed while containers are on it | The dialog counts them. They leave the list and stay on that computer; their threads ask for another place; templates come back to this computer. |
| A host's address is changed | What was made there is looked for at the new address. |
| A host that is this computer after all | Recognized by its address, so the login rule of §3 holds. Elsewhere `host.docker.internal` is that other computer, and the rule does not apply. |
| Registry sign-ins with a host | They are kept on this computer, and the `docker` command passes them on with a pull or build. |
| No internet, slow or cancelled pull | The job shows its log and can be stopped. Docker keeps finished layers, so trying again goes on from there. |
| Registry says "unauthorized" | The error offers Sign in for that registry. |
| Registry with its own certificate | The error says where Docker looks for the certificate. NusaShell does not turn checks off. |
| Disk is full | The error says so and points at the disk use shown on the page. |
| Old images | The image a build replaces is removed when no container uses it. |
| A template in use is deleted | Its containers stay and work. Its secrets go, and the dialog says that first. |
| The image has no `sh` | The build is refused: nothing could run in it. |
| The image has no Git | A warning. The Git tab says so for that container. |
| Podman in place of Docker | Works where its API does. The page names it and says that Docker is what is tested. |
| Limits under rootless Docker | Shown as not applied when Docker reports that it cannot, for example CPU limits before the next sign-in. |
| A container with access to the local network | Internet on means the local network too. The form says it. |
| Skills | The library's skills work. Skills in the container's working folder are found there. |
| Imported conversations | A thread whose container does not exist here opens, and asks for another place to work. |
| A contact with limited access | Cannot use a thread in a container, as on SSH. |
| The setup command fails | The container stays usable and says "setup failed", with the log and a way to run it again. |

## Screens

**Settings → Docker machines**, under SSH machines:

1. One card for Docker: which one, its version, and where it runs; or what is
   missing, with one button that fixes it.
2. Templates, with what each is built from and whether it is ready.
3. Containers: name, template, running or stopped, the threads in it, its ports,
   and Stop, Download files, Delete.
4. Registries: signed in as, Sign in, Sign out.

**A thread's "Runs on" menu** lists this computer, SSH machines, templates as
"New container from …", and containers that exist. A template that is not built
builds from there. The header names the container, and the Files, Git, and
Terminal tabs show what is inside it.

## Consequences

- A container is a second computer to look after: updates inside it, disk, and
  memory. The page shows what is used.
- It protects the computer from a careless model. It is not a wall against
  someone who attacks the kernel, and a container with internet can send out what
  is in it.
- An ordinary thread of an owner in the `docker` group can still be root through
  Docker. That is the group's nature; rootless is the answer to it.

## Alternatives considered

| Option | Why not |
|---|---|
| A Docker of NusaShell's own | The hole it should close stays open for anyone in the `docker` group, it needs a virtual machine on two systems, and its security updates would be ours. |
| A separate system user | Closes the same hole on Linux only, and then the owner's files cannot be read by ordinary threads either. |
| Mounting the project folder | The files would be the computer's again, and with them the risk. |
| The Docker Go SDK | Several dozen dependencies for about twenty calls. |
