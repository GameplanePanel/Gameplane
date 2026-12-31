// Sample names for the dropdowns that are filled from a cluster (spec 053),
// used by the website demo, the screenshots and the tests of those dropdowns.

import { http, HttpResponse } from "msw";
import type { AddressPoolChoices, ClusterChoices } from "@/types";

const pools: AddressPoolChoices = {
  manager: "metallb", available: true, partial: false,
  items: [
    { name: "pool-lan", hint: "192.168.10.0/27" },
    { name: "pool-us-west", hint: "203.0.113.40-203.0.113.60" },
  ],
};

const secrets = (server: string): ClusterChoices => ({
  available: true, partial: false,
  items: [
    { name: `${server}-bot`, keys: ["token", "webhook-url"] },
    { name: `${server}-extra`, keys: ["password"] },
  ],
});

const namespaces: ClusterChoices = {
  available: true, partial: false,
  items: [{ name: "gameplane-events" }, { name: "gameplane-games" }],
};

export const sampleClusterChoices = [
  http.get("/address-pools", () => HttpResponse.json(pools)),
  http.get("/servers/:name/address-pools", () => HttpResponse.json(pools)),
  http.get("/servers/:name/secrets", ({ params }) => HttpResponse.json(secrets(String(params.name)))),
  http.get("/admin/config/general/namespaces", () => HttpResponse.json(namespaces)),
];
