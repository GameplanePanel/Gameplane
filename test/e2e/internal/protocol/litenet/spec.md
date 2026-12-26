# litenet — LiteNetLib client

A small client for [LiteNetLib](https://github.com/RevenantX/LiteNetLib) 1.x (protocol 13), the reliable UDP transport
of several Unity games. `Dial` connects with the game's own request data, `Send` writes one message on the reliable
ordered channel, `Receive` returns the next message.

- Acknowledgements and pings are only answered while `Receive` runs.
- One sent message must fit one packet. Received messages may be fragmented.
- A refusal is a `*DisconnectError` with the server's data, and matches `ErrRejected`.
