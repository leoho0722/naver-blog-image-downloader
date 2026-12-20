import ts from "typescript";
import { describe, expect, it } from "vitest";

/*
 * 看守根目錄 CLAUDE.md 的註解規則：每個宣告的識別字（函式內的區域變數除外）都要有自己的 /** *\/ 註解。
 *
 * TypeScript 的範圍：
 * - 頂層的常數與變數、函式（含 React 元件與 hook，以及 export default memo(function ...) 這類包起來的元件）、
 *   class、interface、type、enum，上方各一則 /** *\/ 註解；
 *   // 與 /* *\/ 註解、內容空白的 /** *\/，以及和宣告之間隔了空行的 /** *\/ 註解（通常是整個檔案的說明）都不算。
 * - class 的每個方法與屬性、enum 的每個成員、interface 與 type 的每個欄位也各一則；
 *   欄位型別裡巢狀的物件型別（包括陣列、泛型參數、tuple 與函式型別的參數裡的）也算。
 * - 一個 const／let 一次宣告多個名稱（例如 const a = 1, b = 2 或解構出兩個以上的名稱）時，一則註解會同時說明它們，所以也算缺漏。
 * - 函式裡宣告的 interface、type、class、enum 要檢查；函式裡的變數與函式（和 Go、Python 一樣算區域變數）不檢查。
 *
 * 這裡抓不到、要靠審查的寫法：
 * - 一則註解同時說明兩個名稱。
 * - 頂層 if 區塊裡的宣告，以及 namespace A.B 這種用點號連寫的 namespace 裡的宣告。
 * 另外，註解和前一個符號寫在同一行（例如 { /** a *\/ a: string }）時會被當成缺漏；Prettier 排版後的程式不會這樣寫。
 * 檔案以 Vite 的 import.meta.glob 讀成文字（不需要 Node 的 fs），再以 TypeScript 編譯器 API 解析。
 */

/** 一個沒有自己 /** *\/ 註解的識別字 */
interface MissingComment {
  /** 識別字所在的行號（從 1 起算） */
  line: number;
  /** 宣告的種類（例如「interface 欄位」），讓失敗訊息看得出要補哪一種註解 */
  kind: string;
  /** 識別字的名稱；成員寫成「所屬型別.成員」 */
  name: string;
}

/**
 * 要檢查的每個檔案：鍵是從 apps/web 起算的路徑（例如 /src/App.tsx），值是檔案內容。
 * 範圍是 src 底下所有 .ts 與 .tsx（含測試與 .d.ts），以及 apps/web 根目錄的設定檔（例如 vite.config.ts）。
 */
const SOURCES = import.meta.glob<string>(["/src/**/*.{ts,tsx}", "/*.ts"], {
  query: "?raw",
  import: "default",
  eager: true,
});

/** 掃描範圍至少要有這麼多個檔案，少於它代表路徑設錯，看守等於沒有做（目前約 80 個） */
const MINIMUM_SCANNED_FILES = 50;

/**
 * 判斷節點正上方有沒有內容不是空白的 /** *\/ 註解。
 * 和節點之間隔了空行的不算：那通常是整個檔案或整段程式的說明，不是這個識別字自己的註解。
 */
function hasJsDoc(node: ts.Node, text: string): boolean {
  const ranges = ts.getLeadingCommentRanges(text, node.getFullStart()) ?? [];
  return ranges.some((range) => {
    const comment = text.slice(range.pos, range.end);
    return (
      comment.startsWith("/**") &&
      comment
        .slice("/**".length, -"*/".length)
        .replace(/^\s*\*/gm, "")
        .trim() !== "" &&
      !/\n[ \t]*\r?\n/.test(text.slice(range.end, node.getStart()))
    );
  });
}

/** 取節點的名稱；沒有名稱的成員（例如索引簽章）寫成它的原始碼 */
function nameOf(node: ts.Node & { name?: ts.Node }): string {
  return node.name ? node.name.getText() : node.getText().split("\n")[0].trim();
}

/** 解構的寫法一次宣告了幾個名稱；一般的名稱算一個 */
function bindingNameCount(name: ts.BindingName): number {
  if (ts.isIdentifier(name)) {
    return 1;
  }
  return name.elements.reduce(
    (total, element) =>
      total +
      (ts.isBindingElement(element) ? bindingNameCount(element.name) : 0),
    0,
  );
}

/**
 * export default 後面的運算式如果宣告了函式或 class（包在 memo(...) 這類呼叫裡的也算），回傳那個函式或 class；
 * 只是匯出既有的名稱或物件（例如 defineConfig({...})）時回傳 undefined
 */
function declaredByDefaultExport(
  expression: ts.Expression,
): ts.FunctionExpression | ts.ArrowFunction | ts.ClassExpression | undefined {
  if (ts.isParenthesizedExpression(expression)) {
    return declaredByDefaultExport(expression.expression);
  }
  if (
    ts.isFunctionExpression(expression) ||
    ts.isArrowFunction(expression) ||
    ts.isClassExpression(expression)
  ) {
    return expression;
  }
  if (ts.isCallExpression(expression) && expression.arguments.length > 0) {
    return declaredByDefaultExport(expression.arguments[0]);
  }
  return undefined;
}

/** 列出一份原始碼裡沒有自己 /** *\/ 註解的識別字，依行號排列 */
function findMissingComments(fileName: string, text: string): MissingComment[] {
  const kind = fileName.endsWith(".tsx") ? ts.ScriptKind.TSX : ts.ScriptKind.TS;
  const sourceFile = ts.createSourceFile(
    fileName,
    text,
    ts.ScriptTarget.Latest,
    true,
    kind,
  );
  const found: MissingComment[] = [];

  /** 記下一筆缺漏 */
  const report = (node: ts.Node, kindName: string, name: string) => {
    const { line } = sourceFile.getLineAndCharacterOfPosition(node.getStart());
    found.push({ line: line + 1, kind: kindName, name });
  };

  /**
   * 檢查型別裡巢狀的物件型別的每個欄位：陣列、聯集、交集、泛型參數（例如 Record<string, {...}>）、
   * tuple 與函式型別的參數裡的物件型別都算
   */
  const checkTypeNode = (typeNode: ts.Node | undefined, owner: string) => {
    if (!typeNode) {
      return;
    }
    if (ts.isTypeLiteralNode(typeNode)) {
      checkMembers(typeNode.members, "type 欄位", owner);
      return;
    }
    ts.forEachChild(typeNode, (child) => checkTypeNode(child, owner));
  };

  /** 檢查 class、interface、type、enum 的每個成員，以及成員型別裡巢狀的物件型別 */
  const checkMembers = (
    members: ts.NodeArray<ts.Node>,
    kindName: string,
    owner: string,
  ) => {
    for (const member of members) {
      if (
        ts.isSemicolonClassElement(member) ||
        ts.isClassStaticBlockDeclaration(member)
      ) {
        continue;
      }
      const name = `${owner}.${nameOf(member)}`;
      if (!hasJsDoc(member, text)) {
        report(member, kindName, name);
      }
      if ("type" in member) {
        checkTypeNode(member.type as ts.TypeNode | undefined, name);
      }
    }
  };

  /** 檢查一個型別或 class 宣告本身與它的成員；local 表示宣告在函式裡 */
  const checkTypeDeclaration = (node: ts.Node, local: boolean): boolean => {
    const prefix = local ? "函式內的 " : "";
    if (ts.isClassDeclaration(node)) {
      if (!hasJsDoc(node, text)) {
        report(node, `${prefix}class`, nameOf(node));
      }
      checkMembers(node.members, "class 成員", nameOf(node));
    } else if (ts.isInterfaceDeclaration(node)) {
      if (!hasJsDoc(node, text)) {
        report(node, `${prefix}interface`, nameOf(node));
      }
      checkMembers(node.members, "interface 欄位", nameOf(node));
    } else if (ts.isTypeAliasDeclaration(node)) {
      if (!hasJsDoc(node, text)) {
        report(node, `${prefix}type`, nameOf(node));
      }
      checkTypeNode(node.type, nameOf(node));
    } else if (ts.isEnumDeclaration(node)) {
      if (!hasJsDoc(node, text)) {
        report(node, `${prefix}enum`, nameOf(node));
      }
      checkMembers(node.members, "enum 成員", nameOf(node));
    } else {
      return false;
    }
    return true;
  };

  /** 檢查頂層（或 declare 區塊裡）的一個敘述 */
  const checkTopLevel = (statement: ts.Statement) => {
    if (ts.isVariableStatement(statement)) {
      const declarations = statement.declarationList.declarations;
      const names = declarations.reduce(
        (total, declaration) => total + bindingNameCount(declaration.name),
        0,
      );
      if (names > 1) {
        report(
          statement,
          "變數（一次宣告多個名稱）",
          declarations
            .map((declaration) => declaration.name.getText())
            .join(", "),
        );
      } else if (!hasJsDoc(statement, text)) {
        report(statement, "變數", declarations[0].name.getText());
      }
      declarations.forEach((declaration) =>
        checkTypeNode(declaration.type, declaration.name.getText()),
      );
    } else if (ts.isFunctionDeclaration(statement)) {
      if (!hasJsDoc(statement, text)) {
        report(statement, "函式", nameOf(statement));
      }
    } else if (
      ts.isModuleDeclaration(statement) &&
      statement.body &&
      ts.isModuleBlock(statement.body)
    ) {
      statement.body.statements.forEach(checkTopLevel);
    } else if (ts.isExportAssignment(statement)) {
      const declared = declaredByDefaultExport(statement.expression);
      if (declared && !hasJsDoc(statement, text)) {
        const name =
          !ts.isArrowFunction(declared) && declared.name
            ? declared.name.getText()
            : "default";
        report(
          statement,
          ts.isClassExpression(declared) ? "class" : "函式",
          name,
        );
      }
    } else {
      checkTypeDeclaration(statement, false);
    }
  };

  /**
   * 走訪函式裡的宣告：型別與 class 要檢查，變數與函式不檢查。
   * 檢查完一個型別或 class 之後仍繼續往裡面走，class 方法裡再宣告的型別也查得到
   */
  const visitLocal = (node: ts.Node, insideFunction: boolean) => {
    if (insideFunction) {
      checkTypeDeclaration(node, true);
    }
    const entersFunction = ts.isFunctionLike(node);
    ts.forEachChild(node, (child) =>
      visitLocal(child, insideFunction || entersFunction),
    );
  };

  sourceFile.statements.forEach(checkTopLevel);
  visitLocal(sourceFile, false);
  return found.sort((left, right) => left.line - right.line);
}

describe("每個識別字都有自己的 /** */ 註解", () => {
  it("src 與根目錄設定檔的每個識別字都有自己的註解，缺漏時列出檔案、行號、種類與名稱", () => {
    const problems = Object.entries(SOURCES).flatMap(([fileName, text]) =>
      findMissingComments(fileName, text).map(
        (missing) =>
          `${fileName}:${missing.line} ${missing.kind} ${missing.name}`,
      ),
    );
    expect(
      problems,
      `下列識別字沒有自己的 /** */ 註解（規則見根目錄 CLAUDE.md 的「程式碼註解與 log 語言」）：\n${problems.join("\n")}`,
    ).toEqual([]);
  });

  it("掃得到 src 與根目錄的設定檔，檔案數不少於 MINIMUM_SCANNED_FILES", () => {
    const fileNames = Object.keys(SOURCES);
    expect(fileNames.length).toBeGreaterThanOrEqual(MINIMUM_SCANNED_FILES);
    expect(fileNames).toContain("/vite.config.ts");
    expect(fileNames).toContain("/src/main.tsx");
    expect(fileNames).toContain("/src/vite-env.d.ts");
  });

  it("合成的原始碼裡每一種缺漏都抓得到，寫好註解的宣告不會被誤判", () => {
    const source = `/** documentedConstant 有自己的註解 */
export const documentedConstant = 1;
// 雙斜線註解不算
const lineCommentOnly = 2;
const bareConstant = 3;
const first = 4, second = 5;
const { left, right } = { left: 1, right: 2 };

/** documentedFunction 有自己的註解 */
function documentedFunction() {
  const localVariable = 6;
  function localFunction() {
    return localVariable;
  }
  interface LocalBare {
    value: number;
  }
  return localFunction();
}

function bareFunction() {}

/** */
function emptyJsDoc() {}

/** Props 有自己的註解 */
interface Props {
  /** documentedField 有自己的註解 */
  documentedField: string;
  bareField: number;
  nested: {
    /** inner 有自己的註解 */
    inner: string;
    bareInner: string;
  };
}

type BareType = {
  field: string;
};

/** Color 有自己的註解 */
enum Color {
  /** Red 有自己的註解 */
  Red,
  Blue,
}

/** Store 有自己的註解 */
class Store {
  /** documentedProperty 有自己的註解 */
  documentedProperty = 1;
  bareProperty = 2;
  bareMethod() {}
}

declare global {
  interface Window {
    bareGlobal: string;
  }
}

export default memo(function Wrapped() {
  return null;
});

/** 這段是檔案說明，和下一行的宣告隔了空行 */

const afterBlankLine = 7;

/**
 */
function multiLineEmptyJsDoc() {}

/** WithGeneric 有自己的註解 */
type WithGeneric = {
  /** map 有自己的註解 */
  map: Record<string, { bareInRecord: string }>;
  /** pair 有自己的註解 */
  pair: [{ bareInTuple: string }];
  /** callback 有自己的註解 */
  callback: (argument: { bareInParameter: string }) => void;
};

/** host 有自己的註解 */
function host() {
  /** Local 有自己的註解 */
  class Local {
    /** method 有自己的註解 */
    method() {
      interface Deep {
        /** value 有自己的註解 */
        value: string;
      }
    }
  }
}
`;
    const found = findMissingComments("sample.ts", source).map(
      (missing) => `${missing.line} ${missing.kind} ${missing.name}`,
    );
    expect(found).toEqual([
      "4 變數 lineCommentOnly",
      "5 變數 bareConstant",
      "6 變數（一次宣告多個名稱） first, second",
      "7 變數（一次宣告多個名稱） { left, right }",
      "15 函式內的 interface LocalBare",
      "16 interface 欄位 LocalBare.value",
      "21 函式 bareFunction",
      "24 函式 emptyJsDoc",
      "30 interface 欄位 Props.bareField",
      "31 interface 欄位 Props.nested",
      "34 type 欄位 Props.nested.bareInner",
      "38 type BareType",
      "39 type 欄位 BareType.field",
      "46 enum 成員 Color.Blue",
      "53 class 成員 Store.bareProperty",
      "54 class 成員 Store.bareMethod",
      "58 interface Window",
      "59 interface 欄位 Window.bareGlobal",
      "63 函式 Wrapped",
      "69 變數 afterBlankLine",
      "73 函式 multiLineEmptyJsDoc",
      "78 type 欄位 WithGeneric.map.bareInRecord",
      "80 type 欄位 WithGeneric.pair.bareInTuple",
      "82 type 欄位 WithGeneric.callback.bareInParameter",
      "91 函式內的 interface Deep",
    ]);
  });
});
