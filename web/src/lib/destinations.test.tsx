import { describe, it, expect } from "vitest";
import { http, HttpResponse } from "msw";
import { act, screen } from "@testing-library/react";
import { server } from "@/test/server";
import { renderWithQuery } from "@/test/render";
import { makeDestination } from "@/test/factories";
import { destinationReferences, useBackupDestinations } from "./destinations";

describe("destinationReferences", () => {
  const first = {name:"daily",uid:"one",approved:true};
  const second = {name:"weekly",uid:"two",approved:false};

  it("preserves an empty result, explicit approval, and unapproved choices", () => {
    expect(destinationReferences([])).toEqual([]);
    const rows = [second,first,{name:"monthly",uid:"three"}];
    expect(destinationReferences(rows)).toEqual(rows);
  });

  it.each([
    {name:"daily"}, {name:"   "}, {name:" weekly"}, {name:"week ly"}, {name:"weekly\n"},
    {uid:"one"}, {uid:"\t"}, {uid:" two"}, {uid:"two "}, {uid:"t wo"}, {approved:true},
    {approved:"false"}, {approved:0}, {approved:null},
  ])("rejects the entire result when a reference is invalid or ambiguous %j", bad => {
    expect(destinationReferences([first,{...second,...bad}])).toBeUndefined();
  });

  it("rejects bare names, missing entries and non-list responses", () => {
    for(const value of [["daily"],[null],null,{items:[first]}]) {
      expect(destinationReferences(value)).toBeUndefined();
    }
  });
});

// A tiny probe component so the hook runs under the real providers; it
// surfaces the selected length, which exercises the query's `select`.
function Probe({ permissions = ["destinations:read"] }: { permissions?: string[] }) {
  const { data, isLoading } = useBackupDestinations(undefined, permissions);
  if (isLoading) return <div>loading</div>;
  return <div>count:{data?.length ?? -1}</div>;
}

describe("useBackupDestinations", () => {
  it("does not request destinations without explicit or contextual read access", async () => {
    let requests = 0;
    server.use(http.get("/backup-destinations", () => {
      requests++;
      return HttpResponse.json({ items: [makeDestination()] });
    }));
    const { client } = renderWithQuery(<Probe permissions={[]} />);
    await act(() => client.invalidateQueries());
    expect(requests).toBe(0);
    expect(screen.getByText("count:-1")).toBeInTheDocument();
  });

  it("selects the items array from the list response", async () => {
    server.use(
      http.get("/backup-destinations", () =>
        HttpResponse.json({ items: [makeDestination({ name: "a" }), makeDestination({ name: "b" })] }),
      ),
    );
    renderWithQuery(<Probe />);
    expect(await screen.findByText("count:2")).toBeInTheDocument();
  });

  it("yields an empty array when there are no destinations", async () => {
    server.use(http.get("/backup-destinations", () => HttpResponse.json({ items: [] })));
    renderWithQuery(<Probe />);
    expect(await screen.findByText("count:0")).toBeInTheDocument();
  });
});
