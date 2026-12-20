## ADDED Requirements

### Requirement: Extraction counts and orders photos by the article's image elements

`download_images_from_naver_blog` SHALL take the image elements that match `img.se-image-resource.egjs-visible` in the article frame, in document order. For each element it SHALL read `data-lazy-src`, or `src` when `data-lazy-src` is absent or empty. When that value starts with `http`, the element's photo URL SHALL be that value with its `?type=<parameter>` query, when present, replaced by `?type=w3840`. Otherwise the element SHALL count as a failure, and the extraction SHALL add the error `第{position}張圖片無法取得 URL` to `errors`, where `{position}` is the element's 1-based position among the image elements.

`image_urls` SHALL hold the distinct photo URLs in the document order of their first occurrence. `successful_downloads` SHALL be the number of URLs in `image_urls`, `failure_downloads` SHALL be the number of elements that count as failures, and `total_images` SHALL be `successful_downloads + failure_downloads`. The extraction SHALL NOT read numbers from the file names of the photo URLs to count, order, or check the photos: no file name SHALL change the URLs in `image_urls`, their order, or the three counts, and the time and memory the extraction spends counting, ordering, and deduplicating the photos SHALL grow only with the number of image elements, never with any number read from a file name. These rules apply once the wait for the image elements has succeeded. When that wait succeeds but no image element is found, the extraction SHALL return `total_images: 0`, `successful_downloads: 0`, `failure_downloads: 0`, `image_urls: []`, and `errors: ["未找到任何圖片"]`.

#### Scenario: Count photos whose file names hold timestamps

- **GIVEN** an article whose image elements carry photo URLs whose file names hold long numbers, such as phone timestamps
- **WHEN** the extraction reads the image elements
- **THEN** every element's photo URL is returned in document order, the counts are the number of elements, and the extraction finishes without building anything sized by those numbers

##### Example: three timestamp file names

- **GIVEN** three image elements whose `data-lazy-src` values are `https://postfiles.pstatic.net/a/900_1795580883373.jpg?type=w80_blur`, `https://postfiles.pstatic.net/a/KakaoTalk_20261204_165701910.jpg?type=w80_blur`, and `https://postfiles.pstatic.net/a/IMG_20261120_172811.jpg?type=w80_blur`
- **WHEN** `download_images_from_naver_blog` runs on the article
- **THEN** `image_urls` is `https://postfiles.pstatic.net/a/900_1795580883373.jpg?type=w3840`, `https://postfiles.pstatic.net/a/KakaoTalk_20261204_165701910.jpg?type=w3840`, `https://postfiles.pstatic.net/a/IMG_20261120_172811.jpg?type=w3840` in that order, `total_images` is 3, `successful_downloads` is 3, `failure_downloads` is 0, and `errors` is empty

#### Scenario: Keep the article order of the photos

- **GIVEN** an article whose image elements carry file names whose numbers do not increase in document order, and an element whose file name holds no number
- **WHEN** the extraction reads the image elements
- **THEN** `image_urls` keeps the document order of the elements, and the element without a number keeps its position

##### Example: numbers out of order

- **GIVEN** four image elements whose `data-lazy-src` values are `https://postfiles.pstatic.net/a/3.jpg?type=w80_blur`, `https://postfiles.pstatic.net/a/photo.jpg?type=w80_blur`, `https://postfiles.pstatic.net/a/1.jpg?type=w80_blur`, and `https://postfiles.pstatic.net/a/2.jpg?type=w80_blur`
- **WHEN** `download_images_from_naver_blog` runs on the article
- **THEN** `image_urls` is the `3.jpg`, `photo.jpg`, `1.jpg`, `2.jpg` URLs with `?type=w3840`, in that order, and `total_images` is 4

#### Scenario: Count an image element without a usable URL as a failure

- **GIVEN** an article with image elements that carry a usable URL in `data-lazy-src` or only in `src`, and image elements without a usable URL
- **WHEN** the extraction reads the image elements
- **THEN** only the usable URLs are returned, each element without a usable URL counts once in `failure_downloads` with an error that names its position, and `total_images` is the sum of the two counts

##### Example: a mix of usable and unusable elements

- **GIVEN** four image elements, in document order: one with `data-lazy-src` `https://postfiles.pstatic.net/a/one.jpg?type=w80_blur`; one with no attributes; one with only `src` `data:image/gif;base64,R0lGODlhAQABAAAAACw=`; and one with only `src` `https://postfiles.pstatic.net/a/four.jpg?type=w80_blur`
- **WHEN** `download_images_from_naver_blog` runs on the article
- **THEN** `image_urls` is `https://postfiles.pstatic.net/a/one.jpg?type=w3840` and `https://postfiles.pstatic.net/a/four.jpg?type=w3840` in that order, `successful_downloads` is 2, `failure_downloads` is 2, `total_images` is 4, and `errors` is `第2張圖片無法取得 URL` and `第3張圖片無法取得 URL` in that order

#### Scenario: Count a repeated photo URL once

- **GIVEN** an article with two image elements whose URLs become the same photo URL after the `?type=` query is replaced
- **WHEN** the extraction reads the image elements
- **THEN** `image_urls` holds that photo URL once, and the repeated element counts neither as a success nor as a failure

##### Example: the same photo in two sizes

- **GIVEN** two image elements whose `data-lazy-src` values are `https://postfiles.pstatic.net/a/1.jpg?type=w80_blur` and `https://postfiles.pstatic.net/a/1.jpg?type=w966`
- **WHEN** `download_images_from_naver_blog` runs on the article
- **THEN** `image_urls` is `https://postfiles.pstatic.net/a/1.jpg?type=w3840` only, `total_images` is 1, `successful_downloads` is 1, `failure_downloads` is 0, and `errors` is empty
