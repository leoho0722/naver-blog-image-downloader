"""核准圖片主機清單的比對測試：模板、打包程式與測試共用的清單必須是同一份

打包服務實際允許下載的主機，由模板 infra/photo-resources.yaml 的 IMAGE_HOSTS 決定。這個檔案檢查 Python 的兩份清單和它相同：
- 打包程式 packager/fetcher.py 的核准清單：模板列出清單以外的主機時，每次打包都會以錯誤代碼 1003 失敗；
  沒有這個檢查時，漏改它要到實際打包才會發現
- flow_wiring.PRODUCTION_IMAGE_HOSTS：流程測試使用的清單，和模板不同時，流程測試測的就不是正式環境的設定

新增或移除主機時，另外兩份清單也要一起改，它們由 Go 的測試和模板比對：
- apps/backend-go/parser.go 的 approvedImageHosts（TestInfraImageHostsMatchGoApprovedList，
  它同時比對 AI 解析器的模板 infra/ai-parser.yaml）
- infra/contract/shared/photo_resources_test.go 的 approvedImageHosts（TestPackagerFunctionSettings）
"""

import re
import unittest
from pathlib import Path

from flow_wiring import PRODUCTION_IMAGE_HOSTS

# 後端模組要在 flow_wiring 設定環境變數並替換 boto3.client 之後才載入，所以排在上面的 flow_wiring 之後匯入
from packager import fetcher

# 照片服務資源模板的路徑：放在 repo 根目錄的 infra 底下，往上數三層就是 repo 根目錄，
# 寫法與 test_route_table_template.API_GATEWAY_TEMPLATE_PATH 相同
PHOTO_RESOURCES_TEMPLATE_PATH = Path(__file__).resolve().parents[3] / "infra" / "photo-resources.yaml"

# 模板裡設定 IMAGE_HOSTS 的那一行：值直接寫成沒有引號的文字（infra/contract/shared 會檢查它是字面值）；註解行以 # 開頭，不會符合
IMAGE_HOSTS_LINE = re.compile(r"^ +IMAGE_HOSTS: (\S+)$", re.MULTILINE)


class ApprovedImageHostsTests(unittest.TestCase):
    """以正式模板的 IMAGE_HOSTS 為準，比對打包程式與測試共用的清單"""

    def setUp(self):
        """讀出模板的 IMAGE_HOSTS；必須剛好一行，讀不到或有兩行以上都直接失敗，避免比對空轉或比錯函式"""
        template_values = IMAGE_HOSTS_LINE.findall(PHOTO_RESOURCES_TEMPLATE_PATH.read_text(encoding="utf-8"))
        self.assertEqual(len(template_values), 1, "模板應該剛好有一行 IMAGE_HOSTS（只有打包服務函式設定它）")
        self.template_value = template_values[0]

    def test_packager_approves_exactly_the_hosts_in_the_template(self):
        """打包程式接受模板的設定，而且核准清單剛好就是這些主機，不多也不少"""
        self.assertEqual(fetcher.get_image_hosts(self.template_value), fetcher._ALLOWED_IMAGE_HOSTS)

    def test_flow_tests_use_the_same_hosts_as_the_template(self):
        """流程測試使用的清單和模板逐字相同"""
        self.assertEqual(PRODUCTION_IMAGE_HOSTS, self.template_value)


if __name__ == "__main__":
    unittest.main()
