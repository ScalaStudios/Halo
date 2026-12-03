npm install -g "bun@${BUN_VERSION:?}"
cd web
bun install --frozen-lockfile
npx tsc --noEmit
bun run build
