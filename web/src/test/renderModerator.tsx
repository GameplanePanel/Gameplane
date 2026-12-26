import { http, HttpResponse } from "msw";
import type { PlayersResp } from "@/types";
import { ResourceTargetProvider } from "@/lib/resourceTarget";
import { PlayersTab } from "@/routes/tabs/Players";
import { makePlayers } from "./factories";
import { renderWithQuery } from "./render";
import { server } from "./server";

export function projectedPlayers(over: Partial<PlayersResp> = {}) {
  const roster = makePlayers(over);
  const rows = roster.entries ?? roster.players.map(displayName => ({displayName}));
  return {
    ...roster,
    entries: rows.map((row,index) => ({
      ...row, targets: {"players.kick":"kick-ref-"+index, "players.ban":"ban-ref-"+index},
    })),
  };
}

export function renderModerator(actions = ["players.roster","players.count","players.kick","players.bans","players.ban","players.unban"]) {
  server.use(http.get("/servers/alpha/players", ({request}) => {
    if (new URL(request.url).searchParams.get("projection") === "capabilities") {
      return HttpResponse.json({capabilities:{kick:true,ban:true,unban:true}});
    }
  }));
  return renderWithQuery(
    <ResourceTargetProvider target={{cluster:"local",namespace:"games",name:"alpha",uid:"alpha-id"}}
      access={{availableActions:actions,canWrite:false,canControl:false,canConsole:false,canDelete:false,
        isOwner:false,isCollaborator:false}}>
      <PlayersTab name="alpha" />
    </ResourceTargetProvider>,
  );
}
