# Pairing address

The pairing URL tells the Orca client what to dial. `omv create` publishes `orca serve` on the host's
`127.0.0.1` only, and by default advertises `127.0.0.1`.

## Recommendation

**Keep `127.0.0.1` as the default**, and set `OMV_PAIRING_ADDRESS` when the client runs elsewhere: to a
hostname or IP address, to which `omv` adds the VM's host port, or to `HOST:PORT` where something in front, such
as a proxy, listens on another port. Nothing is exposed to the network, and it works as is with the desktop app
on the same machine. From another machine it needs a tunnel:

```sh
ssh -N -L 6768:127.0.0.1:6768 user@host     # on the client
```

The user sets up the tunnel: `omv` runs on the host, and cannot start a process on the client.

This is provisional: the desktop app has not been tried (see below).

## Checked

With the `orca` CLI as the client, on the machine running the VMs:

- A pairing URL with `127.0.0.1` connects, and still does after `orca serve` is killed and after the VM is
  stopped or killed and started again.
- It still connects after `omv create --recreate`.
- Two VMs at once are reachable, each on its own port.

## Not checked

These need the desktop app, a second machine or a phone:

- Pairing and reconnection from the desktop app, directly and through `ssh -L`.
- Terminals, chats and file editing.
- Browser previews. A preview on a port of its own would need that port published (`omv create -p`) and, from
  another machine, forwarded too.
- Clients that cannot tunnel, such as the mobile app. They would need a LAN or Tailscale address, both in
  `OMV_PAIRING_ADDRESS` and as something that forwards to the host's `127.0.0.1` (such as `tailscale serve`).
