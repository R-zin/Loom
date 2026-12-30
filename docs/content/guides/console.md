---
title: The console
description: Manage services, keys, operations and callers in a browser, and watch the pool at work.
weight: 100
keywords: [ui, web interface, dashboard, login]
---
Loom comes with a console at `/console/`, in the demo at <http://127.0.0.1:8080/console/>. Sign in with the token of a caller, or with `LOOM_ADMIN_TOKEN` in the beginning. You see and change what that token permits.

![The page of a service in the console. Each of its five keys is a thread. Two are taut and ready, one hangs slack until its limit is over, one is cut because the API refused it, and one is disabled.](../../console.png)

## Read the threads

Each key is a thread that shows the last two minutes, with the present at the right:

- **Taut:** the key is ready.
- **Slack:** it rests, because it has reached a limit. Beside it stands when it comes back.
- **Cut:** the API refuses the key, or fails.

Point at a thread to see what happened when, or click on the name of a key for its recent changes.

The console takes these notes itself while you look. So a thread begins when you open the page, and has gaps where the tab was in the background. For anything older there are [metrics](../operate/monitoring.md).

## What you can do

**On the page of a service** you add, edit, replace, disable and delete keys, and change its settings. Everything takes effect at once.

**Under Operations** you add and edit them as JSON. *Send request* calls an operation with the parameters that you enter, and shows the answer together with the keys that it went through. This is a real request to the API.

**Under Callers** you create tokens, change what they permit, and replace or delete them. A new token is shown once.

**With a platform administrator's token** you can also switch between tenants, with the button at the bottom of the left side.

A few things exist only in the [admin API](../reference/admin-api.md): extra headers of a key, a base URL of its own, its end date and the burst of its quota. The console leaves them as they are when you edit something else.

> [!NOTE]
> As the limit of a key, enter what the API allows. With 100 a minute, Loom sends no more than 100 requests in any minute. The console divides the number for this: a tenth becomes the `burst`, here 10, and the other 90 are `requests`. [Keys and quotas](keys.md#set-a-quota) explains both. If you have chosen another burst through the API, it stays when you change the limit, up to half of the new one.
>
> The limit that you see is the sum of the two. A key with 100 `requests` and no `burst` shows 110, because Loom lets a tenth more through by itself. The limit of a caller works in the same way.

## How safe it is

The console is part of the program and loads nothing from other hosts. It uses the admin API like any other client, so it can do nothing that the token cannot. The token stays in its browser tab and is forgotten when you close it.

If you do not need the console, switch it off with `LOOM_CONSOLE=false`.
