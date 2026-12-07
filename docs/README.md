# YambRouter 文档

| 文档 | 回答的问题 | 读者 |
|---|---|---|
| [00-product.md](./00-product.md) | **我们要做成什么** | 所有人 |
| [01-architecture.md](./01-architecture.md) | **代码在哪、怎么流转** | 贡献者 |
| [02-capability-matrix.md](./02-capability-matrix.md) | **现在已经有什么** | 所有人 |
| [03-roadmap.md](./03-roadmap.md) | **还缺什么** | 维护者 |
| [04-protocol-ir.md](./04-protocol-ir.md) | **归一层怎么设计的** | 协议层贡献者 |
| [05-deployment.md](./05-deployment.md) | **怎么部署与自检** | 运维者 |
| [06-workbench-design.md](./06-workbench-design.md) | **工作台平台怎么设计** | 所有人 |
| [07-frontend-experience-redesign.md](./07-frontend-experience-redesign.md) | **前端体验与视觉如何重构** | 设计与前端贡献者 |

## 纪律

- `01-architecture.md` 只写**代码里存在**的东西，每条带包路径与符号名
- `02-capability-matrix.md` 只记录**已实现**的能力，每条可复现验证
- 未实现的一律进 `03-roadmap.md`，禁止写进架构与能力文档

这条纪律存在的原因：早期架构文档描述的是愿景而非实现，
导致每次阅读都会高估进度，也无法判断"还有多少没做"。
