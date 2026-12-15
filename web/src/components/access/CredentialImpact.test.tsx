import { expect, it } from "vitest";
import { render, screen, within } from "@testing-library/react";
import { CredentialImpact, type IssuanceEffect } from "./CredentialImpact";

it("identifies a required view provided without the matching issuer in each registration",()=>{
  const effects=["east","west"].map(cluster=>({
    duty:"sftp:tokens:issue",viewDuty:"sftp:tokens:read",scope:{cluster,registrationUid:"registered-"+cluster},
    before:{selected:false,view:false},after:{selected:false,view:true},
  }));
  const {rerender}=render(<CredentialImpact effects={effects}/>);
  const east=screen.getAllByRole("article")[0];
  rerender(<CredentialImpact effects={[effects[1],effects[0]]}/>);
  expect(screen.getAllByRole("article")[1]).toBe(east);
  expect(within(east).getByText(/After.*Required view sftp:tokens:read is granted/)).toBeVisible();
  expect(within(east).getByText(/Before.*Issuance unavailable/)).toBeVisible();
});

it("shows the matching registration, view requirement and separate revocation of previously issued SFTP credentials",()=>{
  const effect: IssuanceEffect={
    duty:"sftp:tokens:issue",viewDuty:"sftp:tokens:read",scope:{cluster:"east",registrationUid:"registered-east"},
    before:{selected:true,view:true,broad:true},after:{selected:true,view:false},
  };
  const {rerender}=render(<CredentialImpact effects={[effect]}/>);
  const row=within(screen.getByRole("article"));
  expect(row.getByText("east / registered-east")).toBeVisible();
  expect(row.getByText(/Before.*Issuance and its required view are granted/)).toBeVisible();
  expect(row.getByText(/After.*requires sftp:tokens:read/)).toBeVisible();
  expect(row.getByText(/cluster management grant permits issuance on every registered cluster/)).toBeVisible();
  expect(row.getByText(/existing tokens valid until separately revoked/)).toBeVisible();
  rerender(<CredentialImpact effects={[{...effect,before:effect.after,after:{selected:false,view:false}}]}/>);
  expect(row.getByText(/After.*Issuance unavailable from this role/)).toBeVisible();
  expect(row.queryByText(/every registered cluster/)).toBeNull();
  expect(row.getByText(/existing tokens valid until separately revoked/)).toBeVisible();
});
