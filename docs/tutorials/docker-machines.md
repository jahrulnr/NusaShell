# Run a thread in a container

A thread can work in a Docker container: a separate Linux computer inside yours. The assistant's file tools, commands, terminal, and Git happen in there, so a careless command can break the container and nothing else. The model, your memory, and the conversation stay where NusaShell runs.

NusaShell uses the Docker that is on your computer, or one [on another computer](#use-docker-on-another-computer). It marks what it makes with a label of its own, lists and deletes only that, and never touches your other containers, images, or volumes.

## Install Docker

Open **Settings → Docker machines**. When Docker works, the card at the top says **Ready** and you can go on to templates. When it does not, the card says what is missing and offers the one step that fixes it: **Install Docker**, **Start Docker**, or **Give access**. The dialog lists what the step will do, and anything that needs a restart or a new sign-in, before it starts.

| Your computer | What **Install Docker** does |
|---|---|
| Ubuntu, Debian, Fedora, RHEL and their relatives | adds Docker's own repository and sets Docker up rootless |
| openSUSE | installs the distribution's Docker and sets it up rootless |
| Arch, Alpine | installs the distribution's Docker and adds you to the `docker` group |
| Windows | turns on WSL 2 if it is missing, then installs Docker Desktop for your user |
| macOS | installs Docker Desktop |

Your system asks for your password in its own window; NusaShell does not see it. On a server without a screen, the card shows the commands to run instead. **Installation guide** always has the same steps to follow by hand, with links to Docker's own pages.

Docker Desktop is free for personal use and small companies. Read its terms before you accept them.

### Rootless, or the docker group

Regular Docker on Linux runs as root. To use it without `sudo`, your user has to be in the `docker` group, and that is as good as root: any program you run, also a thread outside a container, can become root through it. Rootless Docker runs as you and can do no more than you can, so NusaShell sets up that one where it can. If you already use the group, it keeps working, and the page says what it means.

With more than one Docker on the computer, pick one under **Which Docker**. Containers that exist stay where they were made.

## Use Docker on another computer

Containers can run on a server instead. Under **Other hosts**, select **Add host** and pick how NusaShell gets there:

- **An SSH machine**: one you saved under **Settings → SSH machines**, with the key or password it has there. Its account needs access to Docker on that machine: the `docker` group, or rootless Docker of its own. NusaShell finds the socket by itself. This is the one to prefer, because nothing has to be opened on the server. Docker on a Windows machine cannot be reached this way.
- **An address**: a host and port such as `server.example.com:2376`, `ssh://user@host`, or the path of a socket on this computer. `ssh://` uses the `ssh` command with its own settings and signs in again for every command, so a saved SSH machine is faster.

For a host and port, **Folder with certificates** is a folder on the computer NusaShell runs on, with the `ca.pem`, `cert.pem`, and `key.pem` that [Docker's guide](https://docs.docker.com/engine/security/protect-access/) has you make. NusaShell reads them there and keeps no copy. Without certificates nothing protects the address: anyone who can reach it is root on that computer, programs in containers there included. NusaShell says so and connects all the same.

**Test** connects and shows what runs there. Then pick the host under **Runs on** in a template. The template is built on that host, for its processor, and its containers run there. To have the same one in two places, export it and import it again. Containers that exist stay where they were made.

A few things to know:

- The `docker` command has to be on this computer too, for building.
- Sign-ins under **Registries** are kept here and work for every host.
- A port you open still opens on this computer.
- A host that is off shows **Does not answer**; everything else goes on. **Remove** takes it and its containers off the list, and leaves the containers on that computer.
- A Swarm manager works like any host: containers run on that one machine. NusaShell does not place them in the swarm, and it does not use Kubernetes.

## Make a template

A template says what a container is made of. Select **New template** and start from a ready one (General, Node.js, Python, Go, or a small Alpine) or from an empty Dockerfile, or choose **A ready image** to use one from Docker Hub or your own registry.

- **Internet**: on to install programs and clone projects. Off, nothing in the container can be sent out.
- **Memory**, **Processors**: how much a container may use. Rootless Docker on some systems cannot hold a container to these; the page says so when that is the case.
- **Setup command**: runs once in each new container, such as `git clone https://github.com/you/project .`.
- **Variables** and **Secrets**: given to commands. Secrets are stored encrypted, but programs in the container can read them, so give only what the work needs.

**Create and build** keeps the template and builds its image. When a build fails, the template says why, and the image before it goes on working. A Dockerfile here has no folder to copy from: `COPY` and `ADD` find nothing of this computer, so fetch files with `RUN`.

**Export** saves the template as an ordinary Dockerfile, with its settings in a comment and secrets by name only. **Import** reads that file, or any Dockerfile.

For a private image, select **Sign in** under **Registries** first. Docker keeps the password where it keeps its own; containers never get it.

## Use it in a thread

Open the thread settings in the composer, then **Workspace**, and pick under **Runs on**: a container that exists, or **New container from …**. From the next message on, the thread works there. The Files, Git, and Terminal tabs show the container too.

A project can have threads on this computer and in containers at the same time. A thread in a container gets the project's instructions and board and can message the project's other threads, but it does not see the project's folders, and no container sees another's files. To work together on files, put two threads in the same container.

If containers are greyed out, the thread runs an agent or a fusion that uses one. Pick a provider model first, or a [model combo](combos.md) that has one.

To see a web page the assistant serves, open **Ports** on the container in Settings and select **Open**. The port is reachable at `127.0.0.1` on this computer and nowhere else.

## What a container can reach

It cannot reach your files, your browser, MCP servers, agents, your Git credentials, or Docker itself. With internet on, it reaches the network the way any program on this computer does, which can include your local network.

With Docker Desktop, programs in a container can also reach services on your computer, NusaShell itself included. There, a container with internet does not start until **Settings → General → Server → Ask for a login** is **Always**.

Files you attach and media the assistant makes stay on this computer. The assistant can read them in the thread; a command in the container does not see them.

## Keep, stop, delete

A container stops by itself after 30 minutes without use (change that in the template) and starts again when a thread needs it. Files in its folder and programs installed in it are kept.

Only you delete a container. **Delete** removes it with every file in it; **Download files** saves its folder first. Its threads stay and ask for another place to work.

NusaShell's backup does not include what is in containers. Push your work to a remote, or download it.

If you delete a container with Docker itself, NusaShell makes it again on the next use and tells the thread what is gone.
