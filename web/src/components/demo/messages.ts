import { defineMessages } from "react-intl";

export const demoBannerMessages = defineMessages({
  notice: { id: "web.components.demo.demo_banner.notice", defaultMessage: "Demo with sample data. Changes stay in this tab and reset when you reload.", description: "Website demo banner: text at the top of every page of the public demo, which runs on sample data in the browser" },
  install: { id: "web.components.demo.demo_banner.install", defaultMessage: "Install Gameplane", description: "Website demo banner: button that opens the install guide on the project website" },
  reset: { id: "web.components.demo.demo_banner.reset", defaultMessage: "Reset demo", description: "Website demo banner: button that reloads the demo and restores the sample data" },
});
