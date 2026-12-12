import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { type AppData, type FieldConfig } from "../core/types";
import { setActiveLanguage } from "../i18n/runtime";
import { FieldInput } from "./ui";

const field: FieldConfig = {
  key: "owner_user_id",
  label: "归属用户",
  type: "select",
  searchable: true,
  required: true,
  optionsFromData: () => [
    { value: "usr_zhang", label: "张三 / zhangsan@example.test" },
    { value: "usr_li", label: "李四 / lisi@example.test" },
  ],
};

function Host({ onChange }: { onChange: (value: string) => void }) {
  const [value, setValue] = useState("");
  return (
    <FieldInput
      field={field}
      data={{} as AppData}
      value={value}
      editing={false}
      onChange={(next) => { setValue(next); onChange(next); }}
    />
  );
}

beforeEach(() => setActiveLanguage("zh-CN"));

describe("searchable select", () => {
  it("leaves the owner empty when tabbing past the open menu", async () => {
    const user = userEvent.setup();
    const onChange = vi.fn();
    render(<><Host onChange={onChange} /><button type="button">Next</button></>);

    await user.tab();
    expect(screen.getByLabelText("归属用户")).toHaveFocus();
    expect(screen.getByText("张三 / zhangsan@example.test")).toBeInTheDocument();
    await user.tab();

    expect(screen.getByRole("button", { name: "Next" })).toHaveFocus();
    expect(onChange).not.toHaveBeenCalled();
    expect(screen.getByLabelText("归属用户")).toHaveValue("");
  });

  it("filters a long option list by typed text", async () => {
    const user = userEvent.setup();
    const onChange = vi.fn();
    render(<Host onChange={onChange} />);

    const input = screen.getByLabelText("归属用户");
    await user.click(input);
    await user.type(input, "lisi");

    expect(screen.getByText("李四 / lisi@example.test")).toBeInTheDocument();
    expect(screen.queryByText("张三 / zhangsan@example.test")).not.toBeInTheDocument();

    await user.keyboard("{Enter}");
    expect(onChange).toHaveBeenLastCalledWith("usr_li");
  });
});
