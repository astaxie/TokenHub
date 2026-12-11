import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { emptyData } from "../domain/catalog";
import { setActiveLanguage } from "../i18n/runtime";
import { ProjectWorkspace } from "./project-workspace";

beforeEach(() => setActiveLanguage("zh-CN"));

function renderWorkspace() {
  const data = emptyData();
  data.users = [
    { id: "usr_zhang", username: "zhang", email: "zhangsan@example.test", name: "张三", role: "user", status: "active" },
    { id: "usr_li", username: "li", email: "lisi@example.test", name: "李四", role: "user", status: "active" },
  ];
  return render(
    <ProjectWorkspace
      mode="edit"
      data={data}
      loading={false}
      onAction={vi.fn()}
      onClose={vi.fn()}
      onCreateMember={vi.fn()}
      onDeleteMember={vi.fn()}
      onEdit={vi.fn()}
      onEditMember={vi.fn()}
      onIssueKey={vi.fn()}
      onSave={vi.fn()}
    />,
  );
}

describe("project workspace owner field", () => {
  it("filters the project owner list by typed email", async () => {
    const user = userEvent.setup();
    renderWorkspace();

    const input = screen.getByLabelText("项目负责人");
    await user.click(input);
    await user.type(input, "lisi");

    expect(screen.getByText("李四 / lisi@example.test")).toBeInTheDocument();
    expect(screen.queryByText("张三 / zhangsan@example.test")).not.toBeInTheDocument();
  });
});
