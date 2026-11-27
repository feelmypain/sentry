import packageJson from "../../package.json";

const currentYear = new Date().getFullYear();

export const APP_CONFIG = {
  name: "Sentry",
  version: packageJson.version,
  license: "AGPL-3.0",
  sourceUrl: "https://github.com/feelmypain/sentry",
  copyright: `© ${currentYear}, Sentry Contributors.`,
  meta: {
    title: "Sentry | Security Testing Console",
    description: "Autonomous security testing console.",
  },
};
