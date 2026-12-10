# W3C SHACL section 1.4: executable example

Source: [SHACL Recommendation, section 1.4](https://www.w3.org/TR/2017/REC-shacl-20170720/#shacl-example).
Copyright © 2017 W3C® (MIT, ERCIM, Keio, Beihang).
[W3C document use rules](https://www.w3.org/Consortium/Legal/copyright-documents) apply to the source material.

The example preserves the original eight data Triples and fifteen Shapes
Triples. Only formatting and namespace declarations from section 1.2 are added.
It retains anonymous property Shapes and the original xsd:date value.

Run [TestSHACLOfficialSection14](../../../shacl_official_example_test.go)
with `go test ./tools/validate -run '^TestSHACLOfficialSection14$' -v -count=1`
from the project root. It reads the Turtle files using goRDFlib's
`shacl.LoadTurtleFile` and calls `shacl.ValidateContext` directly. No SST Stage,
importer or ValidateSHACL adapter is involved. The test prints the actual JSON
and Turtle report and can export the report files. A separate executable is
unnecessary.

Actual result:
`conforms=false`, four violations: Alice/ssn/Pattern, Bob/ssn/MaxCount,
Calvin/birthDate/Closed and Calvin/worksFor/Class. The finding set matches the
website's intended example. Its printed report contains illustrative placeholders
and inconsistent names; it is not a literal golden Turtle report.

Report snapshots are generated on demand and are not versioned. The test asserts
results independently and prints the actual JSON and Turtle with `-v`. Set
`SST_SHACL_EXAMPLE_OUTPUT` to export `actual-report.json`, `actual-report.ttl`
and `parsed-shapes.ttl` into a directory such as the temporary folder below.
Blank Node labels can change between runs.

The engine returns a Go `ValidationReport`. JSON formats its actual Term fields;
the small test helper serializes them into Turtle without the SST importer.
Report root/result labels are assigned by the helper. Original sourceShape
labels remain unchanged, and can be located in `parsed-shapes.ttl` from the same run.

## 中文：输入、实际输出和官网对照

输入文件：

- [data.ttl](data.ttl)：Alice、Bob、Calvin 的数据，保留官网日期 `1971-07-07`。
- [shapes.ttl](shapes.ttl)：官网 PersonShape，保留两个匿名属性 Shape。

这与官方测试集中的 `personexample.ttl` 不同；本例直接采用网页第 1.4 节，
没有替换日期、命名空间或增加其他属性规则。

### 怎样运行

在项目根目录运行现有测试，直接读取两个 Turtle 文件并调用 goRDFlib 的 SHACL：

```powershell
go test ./tools/validate -run '^TestSHACLOfficialSection14$' -v -count=1
```

完整代码见 [shacl_official_example_test.go](../../../shacl_official_example_test.go)。
测试直接调用 goRDFlib，不创建 SST Stage，也不调用 SST 的读取或适配器。
核心调用顺序如下，错误处理及逐字段断言见测试代码：

```go
data, err := shacl.LoadTurtleFile(dataPath)
// After checking err:
shapes, err := shacl.LoadTurtleFile(shapesPath)
// After checking err:
report, err := shacl.ValidateContext(ctx, data, shapes)
```

`shacl.LoadTurtleFile` 是 goRDFlib 提供的 Turtle 读取封装。
测试已经包含逐字段断言和实际报告打印，因此不再保留重复的独立运行程序及其文本输出快照。

需要重新保存输出文件时：

```powershell
$env:SST_SHACL_EXAMPLE_OUTPUT = Join-Path $env:TEMP 'sst-shacl-section14'
go test ./tools/validate -run '^TestSHACLOfficialSection14$' -v -count=1
Remove-Item Env:SST_SHACL_EXAMPLE_OUTPUT
```

该命令将 JSON、Turtle 报告和解析后的 Shapes 写到系统临时目录下的 sst-shacl-section14 文件夹，不修改输入 Turtle。生成文件不再存入 Git。

### 实际结果是什么

**`conforms=false`，共 4 条违规，全部为 `sh:Violation`。**
表中 ex 的命名空间为 `http://example.com/ns#`。

| 节点 | 属性 | 实际返回的组件 | 错误值 | 为什么违规 |
| --- | --- | --- | --- | --- |
| ex:Alice | ex:ssn | sh:PatternConstraintComponent | 字符串 `"987-65-432A"` | 最后一位不是数字，不符合正则 |
| ex:Bob | ex:ssn | sh:MaxCountConstraintComponent | 无 sh:value | 有两个值，而最多允许一个 |
| ex:Calvin | ex:birthDate | sh:ClosedConstraintComponent | `"1971-07-07"^^xsd:date` | closed Shape 没有允许 birthDate |
| ex:Calvin | ex:worksFor | sh:ClassConstraintComponent | ex:UntypedCompany | 该节点没有满足 Company 类型要求 |

运行上述导出命令后，在输出目录查看：

- `actual-report.ttl`：便于阅读的完整 RDF 报告，每条 Triple 独占一行。
- `actual-report.json`：实际 Go 报告字段，Term 按 RDF 文本表示。
- `parsed-shapes.ttl`：同次运行解析后的 Shapes，可按报告中的匿名 sourceShape 标识查到原 Shape。

goRDFlib 返回的是 Go 结构体；这里的 Turtle 由示例辅助函数序列化实际字段，
并再次解析、比较，确认没有丢失违规结果。报告中的 `_:report`、`_:result1` 等标识由
示例辅助函数分配；`sourceShape` 的匿名标识保留原解析值，没有替换成虚构的名称。
两次运行匿名标识可以不同，结果顺序也不作为一致性条件。

### 与官网是否一致

**四项违规的含义和数量一致，但与官网示意报告的文字并非逐字段完全相同：**

| 官网第 1.4 节中的写法 | 实际输出或说明 |
| --- | --- |
| Alice 的组件写成 sh:RegexConstraintComponent | 原包返回 sh:PatternConstraintComponent，与官网第 4.4.3 节的组件定义一致 |
| 最后一条 sourceShape 写成 sh:PersonShape | 原包返回 ex:PersonShape，与输入 Shapes 中定义的 IRI 一致 |
| 正文解释使用 sh:regex | 实际规则和处理组件使用 sh:pattern |
| sourceShape 使用 `... blank node ...` 占位内容 | 实际报告给出匿名属性 Shape 的具体标识 |

官网的结果顺序是 Alice、Bob、Calvin/worksFor、Calvin/birthDate；
本次输出是 Alice、Bob、Calvin/birthDate、Calvin/worksFor。
比较的是违规集合，顺序不影响这四项结果。

### 测试具体断言什么

1. 输入数据为 8 条 Triple，Shapes 为 15 条 Triple。
2. 引擎没有返回处理错误，conforms 为 false，结果数严格为 4。
3. 四条结果一一匹配节点、属性、错误值、实际 sourceShape、约束组件和严重程度。
4. Alice 与 Bob 指向同一个 ssn 匿名 Shape，Calvin 的 worksFor 指向另一个匿名 Shape，closed 结果指向 ex:PersonShape。
5. Bob 的结果没有 sh:value；本例没有 sourceConstraint 和嵌套 details。
6. 实际结果序列化成 Turtle 后再解析，违规结果集合保持一致。
