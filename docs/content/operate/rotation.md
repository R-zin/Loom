---
title: Replace keys and tokens
description: Step by step for keys of an API, tokens of callers and the master key, without interrupting anything.
weight: 30
keywords: [rotate, rotation, renew, expired, leaked, revoked]
---
All secrets can be replaced while Loom runs. The examples use the variables of the [quickstart](../start/quickstart.md).

## Replace a key of an API

If the key has leaked, begin at the provider: make it invalid there first. As long as the pool has another key, Loom moves on to that one, and your callers notice nothing. Then go on as usual:

1. **Create a new key at the provider.** Leave the old one valid for now, if you can.
2. **Put the new key into `.env`**, for example as `ACME_KEY=…`.
3. **Rotate the key in Loom:**

   ```bash
   set -a; . ./.env; set +a
   id=$(curl -sS $LOOM/admin/v1/services/acme/keys -H "$ADMIN" \
     | jq -r '.keys[] | select(.label == "key-3").id')
   jq -n '{secret: env.ACME_KEY}' \
     | curl -sS $LOOM/admin/v1/services/acme/keys/$id/rotate -H "$ADMIN" -d @- \
     | jq -c '{label, secret_version, rotated_at}'
   ```

   ```json {output=true}
   {"label":"key-3","secret_version":2,"rotated_at":"2026-12-29T09:51:07.113412Z"}
   ```

   Requests that are under way finish with the old key. All others use the new one. If you run several processes, it takes up to five seconds until all of them do.
4. **Check that the API accepts it.** By default the keys take turns. So send as many requests as the pool has keys, and look at what became of this one:

   ```bash
   for n in 1 2 3; do
     curl -sS $LOOM/v1/route -H "$APP" -d '{
       "service": "acme",
       "operation": "get-item",
       "params": {"path": {"id": 7}}
     }' | jq -c --arg id $id '.attempts[]
       | select(.key_id == $id) | {status, outcome}'
   done
   ```

   ```json {output=true}
   {"status":200,"outcome":"success"}
   ```

   If it says `auth_failed`, the API has refused the key. Your callers did not notice, because another key took over.
5. **Make the old key invalid at the provider.**
{.steps}

A rotated key keeps its label, weight, quota and extra headers. If those headers change as well, send them along: `{"secret": "…", "headers": {"Acme-Version": "2027-01-01"}}`.

If a provider makes the old key invalid the moment you create a new one, keep at least two keys in the pool. Between the steps 1 and 3, Loom then uses the others.

## Replace the token of a caller

This makes a new token, and the old one stops working at once:

```bash
id=$(curl -sS $LOOM/admin/v1/callers -H "$ADMIN" \
  | jq -r '.callers[] | select(.name == "web-app").id')
curl -sS -X POST $LOOM/admin/v1/callers/$id/rotate -H "$ADMIN" \
  | jq -r '"LOOM_TOKEN=" + .token' >> .env
```

It is the right way after a leak. If the application must not stop for a moment, do it differently: create a second caller with the same role and services, give its token to the application, and delete the first caller when nothing uses it anymore. Its `caller_id` then no longer appears in the [log](monitoring.md#logs).

## Replace the master key

The master key encrypts nothing but the data keys, so replacing it is quick, even with thousands of keys. Loom can know several master keys. It encrypts with the first, and decrypts with all.

1. **Create a new one** with `loom keygen`. If its name before the colon is that of the old one, because both were made on the same day, change the name.
2. **Give Loom both, with the old one first:** `LOOM_MASTER_KEYS=OLD,NEW`. Restart every process. With a single process, skip this step.
3. **Turn the order around:** `LOOM_MASTER_KEYS=NEW,OLD`. Restart every process again.
4. **Encrypt all data keys anew:**

   ```bash
   curl -sS -X POST $LOOM/admin/v1/vault/rewrap -H "$ADMIN" | jq -c
   ```

   ```json {output=true}
   {"rewrapped":0,"current":3,"failed":0}
   ```

   `rewrapped` counts what has changed, and `current` what was up to date. Here that is all of them, since nothing has been replaced yet. If `failed` is not 0, repeat the call. A key that somebody changed at the same moment is counted there.
5. **Remove the old one:** `LOOM_MASTER_KEYS=NEW`. Restart once more.
6. **Keep the old one** as long as you keep backups from that time. They cannot be read without it.
{.steps}

Step 2 is for the time while some processes have restarted and others have not. Without it, a process that knows only the old master key could not read what another has just encrypted with the new one.

## Replace the first administrator's token

`LOOM_ADMIN_TOKEN` is read at the start. Change the variable and restart Loom. Better still, [do without it](../guides/callers.md#replace-the-first-token).
