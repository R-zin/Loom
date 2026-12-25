#!/bin/sh
# Exercises a running `docker compose` stack from the outside.
set -eu
. ./.env
base=http://127.0.0.1:8080
api() { # method path [body] [token]
	curl -sS --fail-with-body -X "$1" "$base$2" -H "Authorization: Bearer ${4:-$LOOM_ADMIN_TOKEN}" -d "${3:-}"
}
api POST /admin/v1/services '{"name":"mock","base_url":"http://mockupstream:9000"}' >/dev/null
for n in 1 2 3; do
	api POST /admin/v1/services/mock/keys "{\"label\":\"key-$n\",\"secret\":\"demo-key-$n\"}" >/dev/null
done
api PUT /admin/v1/services/mock/operations/get-item \
	'{"method":"GET","path":"/v1/items/{id}","request":{"path":{"properties":{"id":{"type":"integer"}}}}}' >/dev/null
token=$(api POST /admin/v1/callers '{"name":"smoke","role":"client"}' | sed 's/.*"token":"\([^"]*\)".*/\1/')

# One key allows 5 requests per 10 seconds, so the pool can serve exactly 15.
# The next request finds every key limited and must learn when to come back.
i=0
while [ $i -lt 15 ]; do
	i=$((i + 1))
	api POST /v1/route "{\"service\":\"mock\",\"operation\":\"get-item\",\"params\":{\"path\":{\"id\":$i}}}" "$token" >/dev/null
done
curl -s -o /dev/null -D - "$base/v1/route" -H "Authorization: Bearer $token" \
	-d '{"service":"mock","operation":"get-item","params":{"path":{"id":16}}}' | tr -d '\r' >headers.tmp
grep -q ' 429' headers.tmp && grep -qi '^retry-after: [0-9]' headers.tmp || { cat headers.tmp; exit 1; }
rm headers.tmp
code=$(curl -s -o /dev/null -w '%{http_code}' "$base/admin/v1/services" -H "Authorization: Bearer $token")
[ "$code" = 403 ] || { echo "a client could read the vault: $code"; exit 1; }
code=$(curl -s -o /dev/null -w '%{http_code}' -X POST "$base/admin/v1/services" -H "Authorization: Bearer $LOOM_ADMIN_TOKEN" \
	-d '{"name":"meta","base_url":"http://169.254.169.254"}')
[ "$code" = 422 ] || { echo "the metadata service was accepted as an upstream: $code"; exit 1; }
echo "smoke test passed"
