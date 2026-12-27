import { http, HttpResponse } from "msw";
import type { ShareLink, ShareLinkCreateRequest } from "@/types";

// VM7ro uses a fixed-width URL to match the design's line breaks.
export function screenshotShareToken(sequence: number) {
  return "example_" + String(sequence).padStart(29, "0");
}

type Row = Omit<ShareLink, "token">;

export function screenshotShares() {
  const lists = new Map<string, Row[]>();
  let sequence = 0;
  function rows(request: Request) {
    const url = new URL(request.url);
    const path = url.pathname.replace(/\/shares\/[^/]+$/, ":shares");
    const key = JSON.stringify([path, url.searchParams.get("cluster"), url.searchParams.get("namespace"),
      request.headers.get("X-Gameplane-Server-UID")]);
    let list = lists.get(key);
    if (!list) {
      list = path.endsWith("/test-server-no-shares:shares") ? [] : [
        {id:"share-1", createdAt:"2026-07-28T00:00:00Z", expiresAt:null, canStart:true},
        {id:"share-2", createdAt:"2026-06-01T00:00:00Z", expiresAt:"2026-06-08T00:00:00Z", canStart:false},
      ];
      lists.set(key, list);
    }
    return list;
  }

  const collection = /\/servers\/[^/]+:shares$/;
  const item = "/servers/:name/shares/:id";
  return [
    http.get(collection, ({request}) => HttpResponse.json(rows(request))),
    http.post(collection, async ({request}) => {
      const body = await request.json() as ShareLinkCreateRequest;
      const row: Row = {
        id: "created-" + ++sequence,
        createdAt: new Date().toISOString(),
        expiresAt: body.neverExpires ? null : body.expiresAt ?? new Date(Date.now() + 7 * 86_400_000).toISOString(),
        canStart: body.canStart,
      };
      rows(request).unshift(row);
      return HttpResponse.json({...row, token:screenshotShareToken(sequence)});
    }),
    http.patch(item, async ({request, params}) => {
      const row = rows(request).find(item => item.id === params.id);
      if (!row) return new HttpResponse(null, {status:404});
      row.canStart = (await request.json() as Pick<Row, "canStart">).canStart;
      return new HttpResponse(null, {status:204});
    }),
    http.delete(item, ({request, params}) => {
      const list = rows(request);
      const index = list.findIndex(item => item.id === params.id);
      if (index === -1) return new HttpResponse(null, {status:404});
      list.splice(index, 1);
      return new HttpResponse(null, {status:204});
    }),
  ];
}
