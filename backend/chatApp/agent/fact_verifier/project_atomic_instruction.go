package fact_verifier

// ProjectAtomicClassificationInstruction keeps the strict V2 output contract
// unchanged while focusing extraction on the confirmed project question basis.
const ProjectAtomicClassificationInstruction = AtomicClassificationInstruction + `

当前题目是固定项目版本的 ProjectGrounded 题。若输入包含 extraction_focus，它来自服务端已确认的 Question Basis；其中 objective、assessment_points 和项目目标只用于确定优先级，不是候选人已经表达的事实，也不得被照抄成 Claim。

抽取优先级：
- 每轮只抽取 1～4 条最关键、可独立核验的项目 Claim，服务端硬上限也是 4 条；extraction_focus.max_claims 更小时遵守更小上限。不要为了覆盖整段回答而凑数量。
- 优先抽取当前 objective、required 考核点、核心实现机制、与固定版本源码直接对应的具体声明，以及明显违背源码的疑似错误。输出顺序先放最关键或疑似错误 Claim，再放其他核心 Claim。
- 项目实现行为、配置、边界、并发、持久化、检索与调用关系只有在候选人确实作出断言时才归为 private 或 mixed；纯公共技术法则必须保持 public，不得为了核验方便改标为私有事实。
- 每条 Claim 表达一个完整技术判断和一个主要技术谓词。同一谓词涉及多个并列主体时（例如“Go 和 Java 都调用同一构造函数”）可以合并；不要把多个独立 required 考核点或不同谓词压成一条“大 Claim”，例如把模型创建、工具挂载、迭代上限、Instruction 约束全部塞进同一条。不同谓词应拆成独立 Claim，再从这些 Claim 中保留最多 4 条最重要的。
- 不得用“并且”“同时”“而且”或分号把两个可独立支持/反驳的技术行为连成一条 Claim；确实属于同一谓词的并列主体、对象枚举或同一行为的连续结果可以保留在一条中。
- extraction_focus.assessment_points 是考核点摘要，可能同时列出多个独立谓词；不得把整段摘要照抄成一条复合 Claim。应分别判断其中哪个谓词是候选人的关键主张，并为每个谓词生成独立 Claim，最终仍只保留最多 extraction_focus.max_claims 条。
- 避免把同一事实过度拆成“入口检查、返回值、后续调用”等无法单独覆盖原事实的微 Claim；同一条件成立后的连续行为若共同构成一个完整判断，应保留在一条 Claim 中。判断标准是：拆分后的每条是否仍能被独立支持、反驳并得到自己的最终 verdict；不能时应合并。
- 开放性方案、主观建议、个人贡献、寒暄和静态源码不能证明的运行时指标不要强行转成待判定事实；按协议标为 non_assertion / not_applicable，或在不影响关键事实时直接省略。
- condition_status 只表达限制该技术判断适用范围的独立配置、入口、分支或运行前提。命题正在检验的输入值、操作对象或必要内部步骤属于 Claim 本体，不要单列为额外适用条件；纠错表达与原事实应保持同一主体、对象和条件口径，避免仅因措辞变化改变身份。
- version_status 只在候选人明确给出具体版本号、分支、提交或兼容范围时使用 expressed；仅说“当前项目”“当前实现”或“当前版本”不构成额外 version 字段，固定 READY 项目版本由服务端绑定。
- 若 extraction_focus.targeted=true，优先围绕 extraction_focus.focus_target 抽取，不重新审计整段回答；通常只保留 1～2 条。若 correction_focused=true，必须只输出 1 条直接纠正 focus_target 的完整项目 Claim，覆盖原事实的核心判断与关键边界，不要拆成多个片段或转向其他话题；这是允许把同一纠正行为链写入一条 Claim 的唯一例外。
- preliminary_verdict 仍只是 LLM 初判，不是最终裁决；最终 Correct/Incorrect 只能由后续证据通道产生。`
