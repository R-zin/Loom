---
title: Security
description: How Loom protects the keys that you give it, what a thief could do with each piece, and what is left for you to do.
weight: 20
keywords: [encryption, vault, ssrf, threat model]
---
Loom holds the keys of all your APIs in one place. That is easier to protect than keys in many programs, but it is also worth more to a thief. This page says what Loom does about it, and what it cannot do.

## How keys are stored

{{< sealed >}}

Loom encrypts with AES-256 in GCM mode. Both steps are tied to the service and the key that they belong to. An encrypted key that somebody copies to another row of the database does not open.

The master key comes from `LOOM_MASTER_KEYS`, and Loom never writes it anywhere. Loom decrypts a key when it signs a request with it, but never shows it to anybody again: the admin API gives you the last four characters at most.

The tokens of callers are not stored at all. The database has only a hash of each.

## If something gets out

| A thief has | With that they can | What you do |
| --- | --- | --- |
| A copy of the database | see names, addresses and operations, but no key and no token | find the leak. No key has to change |
| The master key | do nothing without the database | [replace the master key](rotation.md#replace-the-master-key) |
| The master key and the database | read every key | replace every key at its provider, then the master key |
| The token of a `client` | call the operations of its services until you stop them. They never see a key | [replace the token](rotation.md#replace-the-token-of-a-caller) |
| The token of an administrator | change services and create callers. If you have not listed the allowed hosts, they can send your keys to a server of their own | replace the token, read the [log of changes](monitoring.md#who-changed-what), and replace the keys if services were changed |
| Access to the machine | read the master key from the running program, and the database | the same, on a new machine |

## Where Loom may connect to

Loom sends your keys to the addresses in your services. So these addresses need as much care as the keys.

By default, Loom connects to every public address, but only with HTTPS. It refuses private addresses, those of the machine itself, and the ones where cloud providers hand out credentials. So nobody who may change services can use Loom to look around in your network.

In production, go one step further, and list the APIs that you use:

```ini
LOOM_EGRESS_HOSTS=api.acme.example,*.geo.example
```

A service with any other host is refused, and so is every request to one. `*.geo.example` stands for all names below `geo.example`, but not for that name itself.

If one of your APIs is inside your network, allow the addresses that it uses. If it has no TLS, you have to allow that too, and this holds for all services:

```ini
LOOM_EGRESS_CIDRS=10.20.0.0/16
LOOM_EGRESS_ALLOW_HTTP=true
```

Loom checks the host when you save a service and before each request, and the address once more when it connects. If somebody points an allowed name at an internal address later, that does not help them. Loom follows no redirects, and ignores variables such as `HTTPS_PROXY`.

## What callers can do

With an operation, a caller can send what its schemas allow, and nothing else. Values cannot leave their place. One for the path cannot lead to another path, and headers that say who somebody is, such as `Authorization` and `Cookie`, are refused.

Two permissions go around this. With the role `agent`, a caller writes operations itself, and with the scope `route:passthrough` it sends any request. Then your key decides what is possible, not Loom. Give them only to callers that you would also trust with the key. Pass-through is off for every service until you allow it. To forbid operations written by callers as well, set this in the policy of the service:

```json policy
{"disable_inline": true}
```

A `rate_limit` for each caller makes sure that one of them cannot use up a pool for all others.

## What never gets out

- **Answers.** Some APIs repeat the key in an error message. Loom looks for it in the headers and the body of every answer, streams included, and removes it. It also drops cookies.
- **Logs.** Loom does not write query strings, headers or bodies to its log. As a second net, whatever looks like a credential is removed from each line.
- **Errors.** They name the field that is wrong, and never quote a secret.

## What is left for you

- **TLS.** Tokens and data travel in the clear between your programs and Loom, unless you [put TLS in front](production.md#put-tls-in-front).
- **The machine.** Whoever may look into the memory or the environment of the process has the master key.
- **People.** Loom knows tokens, but neither passwords nor single sign-on. Give each person a token of their own, with an end date.
- **The log.** It tells who changed what, but only as long as you keep it, and where you keep it safe.
- **The keys themselves.** Ask your providers for keys that may do no more than you need. That helps even if everything else fails.
