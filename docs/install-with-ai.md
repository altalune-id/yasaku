# Install yasaku with an AI agent

Steps for a coding agent that sets up yasaku with Docker Compose for its user. A person can follow
them too.

## Rules

- Ask the user before installing software, changing a port, or writing outside the `yasaku` folder.
- Generate secrets with `openssl rand -hex 32`. Never print them, never commit them.
- Never overwrite or delete an existing `.env`. Never run `docker compose down -v`: it deletes the
  data.
- Never change `YASAKU_SECURITY_ENCRYPTION_KEY` once yasaku has started with it.

## Steps

1. Check the tools: `docker compose version` (Compose v2), `openssl version`, `curl --version`. If
   one is missing, tell the user and stop.
2. Ask the user for the admin email, and whether to use port 5150. yasaku listens on localhost
   only; reaching it from other machines needs an HTTPS reverse proxy, which this runbook does not set
   up.
3. If `yasaku/.env` already exists, stop and ask the user: it holds the encryption key. Otherwise
   create the folder, download the files and generate the secrets:

   ```bash
   mkdir -p yasaku && cd yasaku
   curl -fsSLO https://github.com/altalune-id/yasaku/releases/latest/download/compose.yaml
   test -e .env || {
     curl -fsSL -o .env https://github.com/altalune-id/yasaku/releases/latest/download/compose.env.example
     echo "YASAKU_HTTP_STATE_SECRET=$(openssl rand -hex 32)" >> .env
     echo "YASAKU_SECURITY_ENCRYPTION_KEY=$(openssl rand -hex 32)" >> .env
   }
   ```

4. In `.env`, set `YASAKU_GENESIS_EMAIL` to the user's email. Ask the user to type the admin
   password into `YASAKU_GENESIS_PASSWORD` themselves, or generate one and tell them where it is.
   Set `YASAKU_PORT=127.0.0.1:<port>` if the user picked another port.

5. Start it: `docker compose up -d`.
6. Check it:
   1. `docker compose ps` shows `yasaku` as `healthy` within 60 seconds.
   2. `curl -fsS http://localhost:5150/healthz` succeeds (use the chosen port).
   3. If not, read `docker compose logs yasaku --tail=50` and fix what the error names. A line
      starting `config:` names the missing key.
7. Get the one-time setup link with
   `docker compose logs yasaku | grep -o 'http[^"]*onboard?token=[^"]*'`. Give it to the user: they open
   it and create the admin with the same email and password as in `.env`. Do not complete it for
   them.
8. Report to the user: the URL `http://localhost:5150`, the admin email, where `.env` is, that `.env`
   must be backed up, and how to stop (`docker compose down`) and upgrade
   (`docker compose pull && docker compose up -d`).

## Optional settings

Add to `.env`, then run `docker compose up -d`. Keys are listed in
[the README](../README.md#configuration) and in full in [config](config/README.md).
