import assert from "node:assert/strict";
import test from "node:test";
import { importTypeScript } from "./typescript-test-loader.mjs";

const { apiKeyCanManage } = await importTypeScript(new URL("./api-key-management-authz.ts", import.meta.url));

const baseData = {
  projects: [{ id: "prj_authz", name: "Authz Project", status: "active" }],
  resources: {
    "project-members": [
      {
        id: "member_viewer",
        status: "active",
        fields: { project_id: "prj_authz", user_id: "usr_viewer", role: "viewer" },
      },
      {
        id: "member_maintainer",
        status: "active",
        fields: { project_id: "prj_authz", user_id: "usr_maintainer", role: "maintainer" },
      },
    ],
  },
};

const adminIssuedKey = {
  id: "key_admin_issued",
  project_id: "prj_authz",
  owner_user_id: "usr_viewer",
  metadata: { created_by: "usr_admin" },
};

test("API key management actions stay hidden from assigned non-creators", () => {
  assert.equal(apiKeyCanManage(baseData, adminIssuedKey, { id: "usr_viewer", role: "user" }), false);
});

test("API key management actions remain visible to creators and privileged project users", () => {
  assert.equal(apiKeyCanManage(baseData, { ...adminIssuedKey, owner_user_id: "usr_creator", metadata: { created_by: "usr_creator" } }, { id: "usr_creator", role: "user" }), true);
  assert.equal(apiKeyCanManage(baseData, { ...adminIssuedKey, owner_user_id: "usr_viewer", metadata: { created_by: "usr_creator" } }, { id: "usr_creator", role: "user" }), false);
  assert.equal(apiKeyCanManage(baseData, adminIssuedKey, { id: "usr_maintainer", role: "user" }), true);
  assert.equal(apiKeyCanManage(baseData, adminIssuedKey, { id: "usr_admin", role: "admin" }), true);
});

test("legacy assigned API keys fail closed for ordinary users", () => {
  assert.equal(apiKeyCanManage(baseData, { ...adminIssuedKey, metadata: undefined }, { id: "usr_viewer", role: "user" }), false);
});

test("team-based API key management restricts ordinary users and ignores disabled teams", () => {
  const teamKey = { ...adminIssuedKey, project_id: "prj_team" };
  const teamData = {
    projects: [{
      id: "prj_team",
      name: "Team Project",
      status: "active",
      teams: [
        { project_id: "prj_team", team_id: "team_active", role: "maintainer" },
        { project_id: "prj_team", team_id: "team_disabled", role: "maintainer" },
      ],
    }],
    resources: {
      teams: [
        { id: "team_active", status: "active" },
        { id: "team_disabled", status: "disabled" },
      ],
    },
  };
  assert.equal(apiKeyCanManage(teamData, teamKey, { id: "usr_active_leader", role: "team_leader", team_ids: ["team_active"] }), true);
  assert.equal(apiKeyCanManage(teamData, teamKey, { id: "usr_active_member", role: "user", team_ids: ["team_active"] }), false);
  assert.equal(apiKeyCanManage(teamData, teamKey, { id: "usr_disabled_leader", role: "team_leader", team_ids: ["team_disabled"] }), false);
  assert.equal(apiKeyCanManage({ ...teamData, resources: {} }, teamKey, { id: "usr_unloaded_leader", role: "team_leader", team_ids: ["team_active"] }), false);
});

test("server-computed effective_role drives API key management when team directory is incomplete or unloaded", () => {
  const teamKey = { ...adminIssuedKey, project_id: "prj_secondary_maint" };
  const incompleteDirectoryData = {
    projects: [{
      id: "prj_secondary_maint",
      name: "Secondary Maintainer Project",
      status: "active",
      teams: [
        { project_id: "prj_secondary_maint", team_id: "team_primary_viewer", role: "viewer" },
        { project_id: "prj_secondary_maint", team_id: "team_secondary_maint", role: "maintainer" },
      ],
      effective_role: "maintainer",
    }],
    resources: {
      teams: [{ id: "team_primary_viewer", status: "active" }],
    },
  };
  assert.equal(
    apiKeyCanManage(incompleteDirectoryData, teamKey, { id: "usr_leader", role: "team_leader", team_id: "team_primary_viewer", team_ids: ["team_primary_viewer", "team_secondary_maint"] }),
    true,
  );
  assert.equal(
    apiKeyCanManage(
      { ...incompleteDirectoryData, projects: [{ ...incompleteDirectoryData.projects[0], effective_role: "viewer" }] },
      teamKey,
      { id: "usr_leader", role: "team_leader", team_id: "team_primary_viewer", team_ids: ["team_primary_viewer", "team_secondary_maint"] },
    ),
    false,
  );
  assert.equal(
    apiKeyCanManage(
      { ...incompleteDirectoryData, projects: [{ ...incompleteDirectoryData.projects[0], effective_role: "developer" }] },
      teamKey,
      { id: "usr_member", role: "user", team_id: "team_primary_viewer", team_ids: ["team_primary_viewer", "team_secondary_maint"] },
    ),
    false,
  );
});
