# A browser for the agent (agent.BrowserUser): Playwright's MCP server and the
# headless Chromium it drives, with the libraries Chromium needs. An image a
# factory builds for itself, whose agent runs without a sandbox, needs these
# same lines. The server needs the full Chromium, not the headless shell.
ENV PLAYWRIGHT_BROWSERS_PATH=/opt/ms-playwright
RUN npm install -g --no-fund --no-audit @playwright/mcp@0.0.88 \
 && node "$(npm root -g)/@playwright/mcp/node_modules/playwright/cli.js" install --with-deps --no-shell chromium \
 && rm -rf /var/lib/apt/lists/* /root/.npm
