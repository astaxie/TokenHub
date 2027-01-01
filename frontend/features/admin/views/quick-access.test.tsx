import { render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { loadPlanForView } from "../core/data-loading";
import { type AdminUser, type Project } from "../core/types";
import { emptyData } from "../domain/catalog";
import { QuickAPIKeyModal } from "./quick-access";

describe("QuickAPIKeyModal", () => {
  it("shows primary-team projects when Quick Access opens directly without teams loaded, while hiding disabled-team grants", () => {
    const leader: AdminUser = {
      id: "usr_quick_leader",
      username: "quick-leader",
      name: "Quick Leader",
      email: "quick-leader@tokenhub.local",
      role: "team_leader",
      team_id: "team_primary_active",
      team_ids: ["team_primary_active", "team_disabled_grant"],
      status: "active",
    };
    const gatewayPlan = loadPlanForView(leader, "gateway");
    expect(gatewayPlan.overview).toBe(true);
    expect(gatewayPlan.resources).toContain("project-members");
    expect(gatewayPlan.resources).not.toContain("teams");

    const eligibleProject: Project = {
      id: "prj_quick_primary",
      name: "Quick Primary Project",
      team_id: "team_primary_active",
      status: "active",
      teams: [
        { project_id: "prj_quick_primary", team_id: "team_primary_active", role: "team_leader" },
      ],
      effective_role: "maintainer",
      can_issue_api_keys: true,
    };
    const disabledTeamProject: Project = {
      id: "prj_quick_disabled_team",
      name: "Disabled Team Only Project",
      team_id: "team_primary_active",
      status: "active",
      teams: [
        { project_id: "prj_quick_disabled_team", team_id: "team_primary_active", role: "viewer" },
        { project_id: "prj_quick_disabled_team", team_id: "team_disabled_grant", role: "developer" },
      ],
      effective_role: "viewer",
      can_issue_api_keys: false,
    };

    const gatewayData = emptyData();
    gatewayData.projects = [eligibleProject, disabledTeamProject];
    gatewayData.resources["project-members"] = [];

    const { unmount } = render(
      <QuickAPIKeyModal
        data={gatewayData}
        user={leader}
        loading={false}
        onClose={vi.fn()}
        onCreate={vi.fn()}
      />,
    );
    expect(screen.getByText("Quick Primary Project")).toBeInTheDocument();
    expect(screen.queryByText("当前没有可发放 Key 的项目")).not.toBeInTheDocument();
    unmount();

    const blockedData = emptyData();
    blockedData.projects = [disabledTeamProject];
    blockedData.resources["project-members"] = [];
    render(
      <QuickAPIKeyModal
        data={blockedData}
        user={leader}
        loading={false}
        onClose={vi.fn()}
        onCreate={vi.fn()}
      />,
    );
    expect(screen.getByText("当前没有可发放 Key 的项目")).toBeInTheDocument();
  });

  it("keeps secondary active team projects selectable when team directory only lists the primary team", () => {
    const leader: AdminUser = {
      id: "usr_multi_leader",
      username: "multi-leader",
      name: "Multi Leader",
      email: "multi-leader@tokenhub.local",
      role: "team_leader",
      team_id: "team_primary_viewer",
      team_ids: ["team_primary_viewer", "team_secondary_dev"],
      status: "active",
    };
    const secondaryDevProject: Project = {
      id: "prj_secondary_dev",
      name: "Secondary Dev Project",
      team_id: "team_primary_viewer",
      status: "active",
      teams: [
        { project_id: "prj_secondary_dev", team_id: "team_primary_viewer", role: "viewer" },
        { project_id: "prj_secondary_dev", team_id: "team_secondary_dev", role: "developer" },
      ],
      effective_role: "developer",
      can_issue_api_keys: true,
    };

    const data = emptyData();
    data.projects = [secondaryDevProject];
    data.resources.teams = [
      { id: "team_primary_viewer", kind: "teams", name: "Primary Viewer Team", status: "active", fields: {} },
    ];
    data.resources["project-members"] = [];

    render(
      <QuickAPIKeyModal
        data={data}
        user={leader}
        loading={false}
        onClose={vi.fn()}
        onCreate={vi.fn()}
      />,
    );
    expect(screen.getByText("Secondary Dev Project")).toBeInTheDocument();
    expect(screen.queryByText("当前没有可发放 Key 的项目")).not.toBeInTheDocument();
  });
});
